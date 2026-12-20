package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
	"github.com/go-chi/chi/v5"
)

type signupSQLiteSettings struct{}

func (signupSQLiteSettings) Validate() error { return nil }

// newSignupRealServer serves the signup routes over the real auth.Manager and
// BunStore on db, so the duplicate-username message is proven against the
// database's own unique violation rather than a fake.
func newSignupRealServer(t *testing.T, db *database.DB) *httptest.Server {
	t.Helper()
	store := auth.NewBunStore(db)
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	sessionStore, err := NewSessionStore(store)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := NewSessions(SessionConfig{
		CookieName: "godjango_session",
		Lifetime:   time.Hour,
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
		ResetTokens: auth.ResetTokenGenerator{
			Secret:  []byte("reset-secret"),
			Timeout: time.Hour,
		},
		SendReset: func(context.Context, ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(RequestID())
	router.Use(sessions.Middleware)
	router.Use(csrf.Middleware)
	router.Use(Authentication(manager, secret))
	handlers.Routes(router)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	return server
}

type signupOutcome struct {
	status   int
	location string
	body     string
}

// signupAs signs up in a fresh browser (its own cookie jar).
func signupAs(t *testing.T, server *httptest.Server, username string) signupOutcome {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	token := signupCSRFToken(t, client, server.URL+"/accounts/signup/")
	response := signupPostForm(t, client, server.URL+"/accounts/signup/", url.Values{
		"username":   {username},
		"email":      {username + "@example.com"},
		"password1":  {"long-enough-1"},
		"password2":  {"long-enough-1"},
		"csrf_token": {token},
	})
	return signupOutcome{
		status:   response.StatusCode,
		location: response.Header.Get("Location"),
		body:     signupBody(t, response),
	}
}

func signupCSRFToken(t *testing.T, client *http.Client, target string) string {
	t.Helper()
	response, err := client.Get(target)
	if err != nil {
		t.Error(err)
		return ""
	}
	response.Body.Close()
	token := response.Header.Get("X-CSRF-Token")
	if response.StatusCode != http.StatusOK || token == "" {
		t.Errorf("GET %s status=%d token=%q", target, response.StatusCode, token)
	}
	return token
}

func signupPostForm(
	t *testing.T,
	client *http.Client,
	target string,
	values url.Values,
) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, target, strings.NewReader(values.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := client.Do(request)
	if err != nil {
		t.Error(err)
		return &http.Response{StatusCode: 0, Body: http.NoBody}
	}
	return response
}

// signupExerciseRealStore is the shared scenario: sequential duplicates
// (exact and NFKC-equivalent) and a concurrent race on one new username must
// all end in the S11a message, with exactly one user row.
func signupExerciseRealStore(
	t *testing.T,
	server *httptest.Server,
	countUsers func(username string) int,
) {
	t.Helper()
	taken := `id="username-error"><li>A user with that username already exists.</li>`

	first := signupAs(t, server, "alice")
	if first.status != http.StatusSeeOther || first.location != "/" {
		t.Fatalf("first signup: status=%d location=%q body=%q", first.status, first.location, first.body)
	}
	if got := countUsers("alice"); got != 1 {
		t.Fatalf("alice rows = %d, want 1", got)
	}

	for _, username := range []string{"alice", "ａｌｉｃｅ"} {
		again := signupAs(t, server, username)
		if again.status != http.StatusUnprocessableEntity ||
			!strings.Contains(again.body, taken) ||
			!strings.Contains(again.body, `value="`+htmlEscaped(username)+`"`) {
			t.Fatalf("duplicate %q: status=%d body=%q", username, again.status, again.body)
		}
		if strings.Contains(again.body, "long-enough-1") {
			t.Fatalf("duplicate %q echoed the password", username)
		}
	}
	if got := countUsers("alice"); got != 1 {
		t.Fatalf("alice rows after duplicates = %d, want 1", got)
	}

	const racers = 6
	outcomes := make([]signupOutcome, racers)
	var group sync.WaitGroup
	start := make(chan struct{})
	for index := range racers {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			outcomes[index] = signupAs(t, server, "racer")
		}()
	}
	close(start)
	group.Wait()
	created, refused := 0, 0
	for _, outcome := range outcomes {
		switch {
		case outcome.status == http.StatusSeeOther:
			created++
		case outcome.status == http.StatusUnprocessableEntity &&
			strings.Contains(outcome.body, taken):
			refused++
		default:
			t.Fatalf("racing signup: status=%d body=%q", outcome.status, outcome.body)
		}
	}
	if created != 1 || refused != racers-1 {
		t.Fatalf("race: %d created, %d refused; want 1 and %d", created, refused, racers-1)
	}
	if got := countUsers("racer"); got != 1 {
		t.Fatalf("racer rows = %d, want 1", got)
	}
}

func TestSignupDuplicateUsernameOnSQLite(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig(
		"sqlite:"+filepath.Join(t.TempDir(), "signup.sqlite"),
	))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(signupSQLiteSettings{}, auth.App)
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
	server := newSignupRealServer(t, db)
	signupExerciseRealStore(t, server, func(username string) int {
		var count int
		if err := db.Bun().NewRaw(
			"SELECT count(*) FROM auth_users WHERE username = ?", auth.NormalizeUsername(username),
		).Scan(ctx, &count); err != nil {
			t.Fatal(err)
		}
		return count
	})
}
