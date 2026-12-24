package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// turnCountingBackend counts the accounts sign-up asks it to create.
type turnCountingBackend struct {
	*auth.Manager
	created int
}

func (backend *turnCountingBackend) CreateUser(ctx context.Context, options auth.CreateUserOptions) (*auth.User, error) {
	backend.created++
	return backend.Manager.CreateUser(ctx, options)
}

func turnSignupAndSession(t *testing.T, db *database.DB) {
	t.Helper()
	store := auth.NewBunStore(db)
	backend := &turnCountingBackend{Manager: auth.NewManager(store, auth.NewPasswordHasher())}
	handlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
		Backend:       backend,
		SessionSecret: []byte("secret"),
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset"), Timeout: time.Hour},
		SendReset:     func(context.Context, web.ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	handlers.Routes(router)
	post := func(handler http.Handler, confirmation string) *httptest.ResponseRecorder {
		form := url.Values{
			"username": {"alice"}, "email": {"alice@example.com"},
			"password1": {"correct-horse-9"}, "password2": {confirmation},
		}
		request := httptest.NewRequest(http.MethodPost, "/accounts/signup/", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}

	// A form that is refused is shown again, session or not.
	if refused := post(router, "correct-horse-8"); refused.Code != http.StatusUnprocessableEntity || backend.created != 0 {
		t.Errorf("a refused form without a session = %d with %d accounts created, want 422 and 0", refused.Code, backend.created)
	}
	missing := post(router, "correct-horse-9")
	if missing.Code != http.StatusInternalServerError || !strings.Contains(missing.Body.String(), "session_unavailable") {
		t.Errorf("sign-up without a session = %d %s, want 500 session_unavailable", missing.Code, missing.Body)
	}
	if backend.created != 0 {
		t.Errorf("sign-up without a session asked for %d accounts, want 0", backend.created)
	}

	// The same form signs up where there is a session.
	sessionStore, err := web.NewSessionStore(store)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := web.NewSessions(web.SessionConfig{CookieName: "session", Lifetime: time.Hour}, sessionStore)
	if err != nil {
		t.Fatal(err)
	}
	made := post(sessions.Middleware(router), "correct-horse-9")
	if made.Code != http.StatusSeeOther || backend.created != 1 || len(made.Result().Cookies()) != 1 {
		t.Errorf("sign-up with a session = %d with %d accounts created and %d cookies, want 303, 1 and 1: %s",
			made.Code, backend.created, len(made.Result().Cookies()), made.Body)
	}
}

func TestSignupLooksForTheSessionBeforeItCreatesTheAccountOnSQLite(t *testing.T) {
	turnSignupAndSession(t, testdb.SQLite(t, auth.App))
}
