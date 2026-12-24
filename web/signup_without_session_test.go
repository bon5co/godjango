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
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// A sign-up that answers 500 because there is no session must not have created
// the account: the visitor's retry would be told the username is taken.
func TestSignupWithoutSessionMiddlewareCreatesNoAccount(t *testing.T) {
	db := testdb.SQLite(t, auth.App)
	manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
	handlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
		Backend:       manager,
		SessionSecret: []byte("secret"),
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset"), Timeout: time.Hour},
		SendReset:     func(context.Context, web.ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	handlers.Routes(router)

	form := url.Values{
		"username": {"alice"}, "email": {"alice@example.com"},
		"password1": {"correct-horse-9"}, "password2": {"correct-horse-9"},
	}
	request := httptest.NewRequest(http.MethodPost, "/accounts/signup/", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("sign-up = %d, want 500", recorder.Code)
	}
	user, err := manager.Authenticate(context.Background(), "alice", "correct-horse-9")
	if err != nil {
		t.Fatal(err)
	}
	if user != nil {
		t.Errorf("the account %q exists although sign-up answered 500", user.Username)
	}
}
