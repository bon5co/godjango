package web

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
	"github.com/go-chi/chi/v5"
)

type overlapSettings struct{}

func (overlapSettings) Validate() error { return nil }

type overlapApp struct {
	server  *httptest.Server
	db      *database.DB
	entered chan struct{}
	release chan struct{}
}

// The chain, its order and every setting are the ones
// management/scaffold.go writes into a new project (DEBUG=true only so the
// cookies travel over the plain-HTTP test server).
func overlapNewApp(t *testing.T) *overlapApp {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(t.TempDir(), "app.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(overlapSettings{}, auth.App)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := migrations.CollectForDialect(configured, db.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	store := auth.NewBunStore(db)
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	for _, name := range []string{"alice", "bob"} {
		password := name + "-password"
		if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: name, Password: &password}); err != nil {
			t.Fatal(err)
		}
	}
	sessionStore, err := NewSessionStore(store)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := NewSessions(SessionConfig{
		CookieName:  "godjango_session",
		Lifetime:    24 * time.Hour,
		IdleTimeout: 30 * time.Minute,
	}, sessionStore)
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("session-secret")
	handlers, err := NewAuthHandlers(AuthHandlerConfig{
		Backend:       manager,
		SessionSecret: secret,
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: 24 * time.Hour},
		SendReset:     func(context.Context, ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	app := &overlapApp{db: db, entered: make(chan struct{}), release: make(chan struct{})}
	stateless := StatelessPaths{"/static"}
	router := chi.NewRouter()
	for _, middleware := range []Middleware{
		TrustedProxy(TrustedProxyConfig{}),
		RequestID(),
		Recover(),
		SecurityHeaders(SecurityHeadersConfig{}),
		BodyLimits{Default: 1 << 20}.Middleware(),
		stateless.Exempt(sessions.Middleware),
		stateless.Exempt(csrf.Middleware),
		stateless.Exempt(Authentication(manager, secret)),
	} {
		router.Use(middleware)
	}
	handlers.Routes(router)
	router.With(RequireAuthentication()).Get("/me", func(w http.ResponseWriter, r *http.Request) {
		user, _ := CurrentUser(r)
		_, _ = io.WriteString(w, user.Username)
	})
	// A slow page. It only reads; it never touches the session.
	router.With(RequireAuthentication()).Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		app.entered <- struct{}{}
		<-app.release
		_, _ = io.WriteString(w, "report")
	})
	app.server = httptest.NewServer(router)
	t.Cleanup(app.server.Close)
	return app
}

func overlapBrowser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (app *overlapApp) get(t *testing.T, client *http.Client, path string) (int, string, http.Header) {
	t.Helper()
	response, err := client.Get(app.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(body), response.Header
}

func (app *overlapApp) post(t *testing.T, client *http.Client, path string, values url.Values) int {
	t.Helper()
	_, _, header := app.get(t, client, "/accounts/login/")
	values.Set("csrf_token", header.Get("X-CSRF-Token"))
	response, err := client.Post(app.server.URL+path, "application/x-www-form-urlencoded", strings.NewReader(values.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	return response.StatusCode
}

func (app *overlapApp) login(t *testing.T, client *http.Client, name string) {
	t.Helper()
	if status := app.post(t, client, "/accounts/login/", url.Values{
		"username": {name}, "password": {name + "-password"},
	}); status != http.StatusSeeOther {
		t.Fatalf("login %s = %d", name, status)
	}
}

// startSlow sends GET /slow with the browser's current cookies and returns once
// the handler is running. The returned func lets it finish.
func (app *overlapApp) startSlow(t *testing.T, client *http.Client) func() []*http.Cookie {
	t.Helper()
	done := make(chan []*http.Cookie, 1)
	go func() {
		response, err := client.Get(app.server.URL + "/slow")
		if err != nil {
			t.Error(err)
			done <- nil
			return
		}
		_, _ = io.ReadAll(response.Body)
		response.Body.Close()
		done <- response.Cookies()
	}()
	<-app.entered
	return func() []*http.Cookie {
		app.release <- struct{}{}
		return <-done
	}
}

func (app *overlapApp) rows(t *testing.T) int {
	t.Helper()
	var count int
	if err := app.db.Bun().NewRaw("SELECT count(*) FROM auth_sessions").Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestLogoutSurvivesAnOverlappingRequest(t *testing.T) {
	app := overlapNewApp(t)
	browser := overlapBrowser(t)
	app.login(t, browser, "alice")

	finish := app.startSlow(t, browser)
	if status := app.post(t, browser, "/accounts/logout/", url.Values{}); status != http.StatusSeeOther {
		t.Fatalf("logout = %d", status)
	}
	if status, _, _ := app.get(t, browser, "/me"); status != http.StatusUnauthorized {
		t.Fatalf("directly after logout /me = %d", status)
	}
	if rows := app.rows(t); rows != 0 {
		t.Fatalf("directly after logout rows = %d", rows)
	}
	cookies := finish()
	for _, cookie := range cookies {
		if cookie.Name == "godjango_session" && cookie.Value != "" {
			t.Errorf("the slow response re-issued the logged-out session cookie (Max-Age=%d)", cookie.MaxAge)
		}
	}
	if rows := app.rows(t); rows != 0 {
		t.Errorf("session rows after logout and the slow response = %d, want 0 (logout destroys the row)", rows)
	}
	if status, body, _ := app.get(t, browser, "/me"); status != http.StatusUnauthorized {
		t.Errorf("after logout the browser is signed in again: GET /me = %d %q, want 401", status, body)
	}
}

func TestUserSwitchSurvivesAnOverlappingRequest(t *testing.T) {
	app := overlapNewApp(t)
	browser := overlapBrowser(t)
	app.login(t, browser, "alice")

	finish := app.startSlow(t, browser) // still in flight as alice
	app.login(t, browser, "bob")
	if _, body, _ := app.get(t, browser, "/me"); body != "bob" {
		t.Fatalf("after switching user /me = %q", body)
	}
	finish()
	if status, body, _ := app.get(t, browser, "/me"); body != "bob" {
		t.Errorf("bob signed in, then an older request of alice finished: GET /me = %d %q, want bob", status, body)
	}
}

// Changing the password is the other privilege change: the older request
// puts the old cookie back into the browser, which signs the user out.
func TestPasswordChangeSurvivesAnOverlappingRequest(t *testing.T) {
	app := overlapNewApp(t)
	browser := overlapBrowser(t)
	app.login(t, browser, "alice")

	finish := app.startSlow(t, browser)
	if status := app.post(t, browser, "/accounts/password-change/", url.Values{
		"old_password":  {"alice-password"},
		"new_password1": {"a-brand-new-password"},
		"new_password2": {"a-brand-new-password"},
	}); status != http.StatusSeeOther {
		t.Fatalf("password change = %d", status)
	}
	if _, body, _ := app.get(t, browser, "/me"); body != "alice" {
		t.Fatalf("directly after password change /me = %q", body)
	}
	finish()
	if status, body, _ := app.get(t, browser, "/me"); body != "alice" {
		t.Errorf("after the slow response the user who just changed password is signed out: GET /me = %d %q", status, body)
	}
}
