package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
)

// queryingBackend stands for a custom AuthBackend over an application's own
// tables: a null character it is handed fails in its query.
type queryingBackend struct{ *fakeAuthBackend }

var errQueryFailed = errors.New("syntax error at or near \":\"")

func (queryingBackend) Authenticate(context.Context, string, string) (*auth.User, error) {
	return nil, errQueryFailed
}

func (queryingBackend) UsersByEmail(context.Context, string) ([]*auth.User, error) {
	return nil, errQueryFailed
}

func (queryingBackend) CreateUser(context.Context, auth.CreateUserOptions) (*auth.User, error) {
	return nil, errQueryFailed
}

func TestAuthFormsKeepNullCharactersFromTheBackend(t *testing.T) {
	handlers, err := NewAuthHandlers(AuthHandlerConfig{
		Backend:       queryingBackend{&fakeAuthBackend{}},
		SessionSecret: []byte("secret"),
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset"), Timeout: time.Hour},
		SendReset:     func(context.Context, ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	handlers.Routes(router)
	signup := func(username, email, password string) url.Values {
		return url.Values{"username": {username}, "email": {email}, "password1": {password}, "password2": {password}}
	}
	for _, test := range []struct {
		name, path string
		values     url.Values
	}{
		{"login username", "/accounts/login/", url.Values{"username": {"ro\x00ot"}, "password": {"x"}}},
		{"login password", "/accounts/login/", url.Values{"username": {"root"}, "password": {"x\x00"}}},
		{"signup username", "/accounts/signup/", signup("ro\x00ot", "root@example.com", "long-enough-1")},
		{"signup email", "/accounts/signup/", signup("root", "\"ro\x00ot\"@example.com", "long-enough-1")},
		{"signup password", "/accounts/signup/", signup("root", "root@example.com", "long-enough\x00")},
		{"reset email", "/accounts/password-reset/", url.Values{"email": {"ro\x00ot@example.com"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(test.values.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != http.StatusUnprocessableEntity {
				t.Errorf("status = %d, want 422: %s", response.Code, response.Body)
			}
		})
	}
}
