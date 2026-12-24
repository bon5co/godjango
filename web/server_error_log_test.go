package web

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"
	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
)

// siteBrokenBackend is the fake backend with a store that can be made to fail,
// one operation at a time.
type siteBrokenBackend struct {
	*fakeAuthBackend
	authenticate, byID, byEmail, setPassword, create, record error
	recorded                                                 int
}

func (backend *siteBrokenBackend) Authenticate(ctx context.Context, username, password string) (*auth.User, error) {
	if backend.authenticate != nil {
		return nil, backend.authenticate
	}
	return backend.fakeAuthBackend.Authenticate(ctx, username, password)
}

func (backend *siteBrokenBackend) UserByID(ctx context.Context, id string) (*auth.User, error) {
	if backend.byID != nil {
		return nil, backend.byID
	}
	return backend.fakeAuthBackend.UserByID(ctx, id)
}

func (backend *siteBrokenBackend) UsersByEmail(ctx context.Context, email string) ([]*auth.User, error) {
	if backend.byEmail != nil {
		return nil, backend.byEmail
	}
	return backend.fakeAuthBackend.UsersByEmail(ctx, email)
}

func (backend *siteBrokenBackend) SetPassword(ctx context.Context, user *auth.User, password string) error {
	if backend.setPassword != nil {
		return backend.setPassword
	}
	return backend.fakeAuthBackend.SetPassword(ctx, user, password)
}

func (backend *siteBrokenBackend) CreateUser(ctx context.Context, options auth.CreateUserOptions) (*auth.User, error) {
	if backend.create != nil {
		return nil, backend.create
	}
	return backend.fakeAuthBackend.CreateUser(ctx, options)
}

func (backend *siteBrokenBackend) RecordLogin(context.Context, *auth.User) error {
	backend.recorded++
	return backend.record
}

// siteAccounts serves the account pages over backend.
func siteAccounts(t *testing.T, backend AuthBackend, config AuthHandlerConfig) *authHTTPFixture {
	t.Helper()
	sessions, err := NewSessions(SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour}, memstore.New())
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeAuthBackend{users: map[string]*auth.User{}, passwords: map[string]string{}}
	config.Backend = backend
	config.SessionSecret = []byte("session-secret")
	config.ResetTokens = auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour}
	if config.SendReset == nil {
		config.SendReset = func(context.Context, ResetMessage) error { return nil }
	}
	handlers, err := NewAuthHandlers(config)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(RequestID(), sessions.Middleware, csrf.Middleware, Authentication(backend, config.SessionSecret))
	handlers.Routes(router)
	router.With(RequireAuthentication()).Get("/protected", func(http.ResponseWriter, *http.Request) {})
	router.Get("/", func(response http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(response, CSRFToken(request))
	})
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	client.Jar = jar
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &authHTTPFixture{t: t, server: server, client: client, backend: fake, headers: http.Header{}}
}

func siteBroken() *siteBrokenBackend {
	user := &auth.User{
		ID: "user-1", Username: "alice", Email: "alice@example.com",
		PasswordHash: "encoded-correct", IsActive: true,
	}
	return &siteBrokenBackend{fakeAuthBackend: &fakeAuthBackend{
		users:     map[string]*auth.User{"alice": user},
		passwords: map[string]string{"alice": "correct"},
	}}
}

// Every 500 of the account pages and of Authentication leaves one error record
// with the request ID, the code and the cause, and nothing secret.
func TestEvery500OfTheAccountPagesIsLoggedWithItsCause(t *testing.T) {
	cause := errors.New("the database went away")
	change := url.Values{"old_password": {"correct"}, "new_password1": {"changed-secret-9"}, "new_password2": {"changed-secret-9"}}
	signup := url.Values{"username": {"mallory"}, "email": {"mallory@example.com"}, "password1": {"long-enough-1"}, "password2": {"long-enough-1"}}
	login := url.Values{"username": {"alice"}, "password": {"correct"}}
	reset := url.Values{"new_password1": {"changed-secret-9"}, "new_password2": {"changed-secret-9"}}
	confirm := func(fixture *authHTTPFixture, backend *siteBrokenBackend) string {
		user := backend.users["alice"]
		token, err := auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour}.Make(user)
		if err != nil {
			fixture.t.Fatal(err)
		}
		return "/accounts/password-reset/" + base64.RawURLEncoding.EncodeToString([]byte(user.ID)) + "/" + token + "/"
	}
	for _, test := range []struct {
		name     string
		signedIn bool
		fail     func(*siteBrokenBackend)
		path     string
		form     url.Values
		code     string
	}{
		{name: "sign in", fail: func(b *siteBrokenBackend) { b.authenticate = cause }, path: "/accounts/login/", form: login, code: "auth_unavailable"},
		{name: "last login on sign in", fail: func(b *siteBrokenBackend) { b.record = cause }, path: "/accounts/login/", form: login, code: "auth_unavailable"},
		{name: "sign up", fail: func(b *siteBrokenBackend) { b.create = cause }, path: "/accounts/signup/", form: signup, code: "auth_unavailable"},
		{name: "last login on sign up", fail: func(b *siteBrokenBackend) { b.record = cause }, path: "/accounts/signup/", form: signup, code: "auth_unavailable"},
		{name: "reset request", fail: func(b *siteBrokenBackend) { b.byEmail = cause }, path: "/accounts/password-reset/", form: url.Values{"email": {"alice@example.com"}}, code: "auth_unavailable"},
		{name: "reset confirmation", fail: func(b *siteBrokenBackend) { b.setPassword = cause }, form: reset, code: "auth_unavailable"},
		{name: "old password check", signedIn: true, fail: func(b *siteBrokenBackend) { b.authenticate = cause }, path: "/accounts/password-change/", form: change, code: "auth_unavailable"},
		{name: "password change", signedIn: true, fail: func(b *siteBrokenBackend) { b.setPassword = cause }, path: "/accounts/password-change/", form: change, code: "auth_unavailable"},
		{name: "authentication", signedIn: true, fail: func(b *siteBrokenBackend) { b.byID = cause }, path: "/protected", code: "auth_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := siteBroken()
			fixture := siteAccounts(t, backend, AuthHandlerConfig{})
			if test.signedIn {
				fixture.login(t)
			}
			path := test.path
			if path == "" {
				path = confirm(fixture, backend)
			}
			var token string
			if test.form != nil {
				token = fixture.csrfToken(t, "/")
			}
			test.fail(backend)
			logged := siteCaptureLog(t)
			var response *http.Response
			if test.form == nil {
				response = fixture.get(t, path)
			} else {
				form := url.Values{"csrf_token": {token}}
				for name, values := range test.form {
					form[name] = values
				}
				response = fixture.postForm(t, path, form)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), test.code) {
				t.Fatalf("status %d body %q, want 500 %s", response.StatusCode, body, test.code)
			}
			record := logged.String()
			if strings.Count(record, "level=ERROR") != 1 {
				t.Errorf("log = %q, want one error record", record)
			}
			for _, want := range []string{
				"request_id=" + response.Header.Get("X-Request-ID"), "code=" + test.code, cause.Error(),
			} {
				if !strings.Contains(record, want) {
					t.Errorf("log = %q, want %q in it", record, want)
				}
			}
			secrets := []string{"correct", "long-enough-1", "changed-secret-9", "session-secret", "reset-secret"}
			if token != "" {
				secrets = append(secrets, token)
			}
			if test.path == "" {
				secrets = append(secrets, strings.Split(path, "/")[4])
			}
			for _, cookie := range fixture.client.Jar.Cookies(mustURL(t, fixture.server.URL)) {
				secrets = append(secrets, cookie.Value)
			}
			for _, secret := range secrets {
				if strings.Contains(record, secret) {
					t.Errorf("log = %q holds the secret %q", record, secret)
				}
			}
		})
	}
}

func TestAMisconfigured500IsLogged(t *testing.T) {
	for name, test := range map[string]struct {
		middleware Middleware
		code       string
	}{
		"Authentication without a backend": {Authentication(nil, []byte("secret")), "auth_unavailable"},
		"Authentication without a secret":  {Authentication(siteBroken(), nil), "auth_unavailable"},
		"BodyLimit of zero":                {BodyLimit(0), "invalid_body_limit"},
	} {
		t.Run(name, func(t *testing.T) {
			logged := siteCaptureLog(t)
			response := httptest.NewRecorder()
			Chain(http.NotFoundHandler(), RequestID(), test.middleware).
				ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
			if response.Code != http.StatusInternalServerError {
				t.Fatalf("status %d, want 500", response.Code)
			}
			record := logged.String()
			if strings.Count(record, "level=ERROR") != 1 || !strings.Contains(record, "code="+test.code) ||
				!strings.Contains(record, "request_id="+response.Header().Get("X-Request-ID")) ||
				!strings.Contains(record, "error=") {
				t.Errorf("log = %q", record)
			}
		})
	}
}
