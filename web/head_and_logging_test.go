package web_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

type multipartSettings struct{}

func (multipartSettings) Validate() error { return nil }

type failingBackend struct{}

var errDatabaseDown = errors.New("connection refused: database is down")

func (failingBackend) Authenticate(context.Context, string, string) (*auth.User, error) {
	return nil, errDatabaseDown
}
func (failingBackend) UserByID(context.Context, string) (*auth.User, error) {
	return nil, errDatabaseDown
}
func (failingBackend) UsersByEmail(context.Context, string) ([]*auth.User, error) {
	return nil, errDatabaseDown
}
func (failingBackend) SetPassword(context.Context, *auth.User, string) error { return errDatabaseDown }
func (failingBackend) CreateUser(context.Context, auth.CreateUserOptions) (*auth.User, error) {
	return nil, errDatabaseDown
}

func multipartHandler(t *testing.T) http.Handler {
	t.Helper()
	sessions, err := web.NewSessions(web.SessionConfig{CookieName: "s", Lifetime: time.Hour}, memstore.New())
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := web.NewCSRF(web.CSRFConfig{CookieName: "c"})
	if err != nil {
		t.Fatal(err)
	}
	configured, err := project.New(multipartSettings{})
	if err != nil {
		t.Fatal(err)
	}
	router, err := web.NewRouter(web.RouterConfig{Project: configured, Middleware: []web.Middleware{
		web.RequestID(), web.Recover(), sessions.Middleware, csrf.Middleware, web.Authentication(failingBackend{}, []byte("secret")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	handlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
		Backend: failingBackend{}, SessionSecret: []byte("secret"),
		ResetTokens: auth.ResetTokenGenerator{Secret: []byte("secret"), Timeout: time.Hour},
		SendReset:   func(context.Context, web.ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	handlers.Routes(router)
	router.Get("/boom", func(http.ResponseWriter, *http.Request) {
		var books []string
		_ = books[3]
	})
	_ = chi.Router(router)
	return router
}

func TestServerErrorsAreLoggedWithTheirCause(t *testing.T) {
	handler := multipartHandler(t)
	server := httptest.NewServer(handler)
	defer server.Close()
	previous := slog.Default()
	defer slog.SetDefault(previous)
	for _, attempt := range []struct{ name, path, form, want string }{
		{"login", "/accounts/login/", "username=ada&password=secret-pw", "database is down"},
		{"signup", "/accounts/signup/", "username=ada&email=ada%40example.com&password1=long-enough-1&password2=long-enough-1", "database is down"},
		{"reset", "/accounts/password-reset/", "email=ada%40example.com", "database is down"},
		{"panic", "/boom", "", "index out of range"},
	} {
		t.Run(attempt.name, func(t *testing.T) {
			var log bytes.Buffer
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
			client := plainClient(t)
			method, body := http.MethodGet, io.Reader(nil)
			if attempt.form != "" {
				page, err := client.Get(server.URL + "/accounts/login/")
				if err != nil {
					t.Fatal(err)
				}
				text, _ := io.ReadAll(page.Body)
				token := strings.Split(strings.Split(string(text), "name=\"csrf_token\" value=\"")[1], "\"")[0]
				method, body = http.MethodPost, strings.NewReader(attempt.form+"&csrf_token="+url.QueryEscape(token))
			}
			request, _ := http.NewRequest(method, server.URL+attempt.path, body)
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			answer, _ := io.ReadAll(response.Body)
			if response.StatusCode != http.StatusInternalServerError {
				t.Fatalf("status %d %s", response.StatusCode, answer)
			}
			id := response.Header.Get("X-Request-ID")
			t.Logf("client got %s | server logged %q", strings.TrimSpace(string(answer)), log.String())
			if !strings.Contains(log.String(), id) || !strings.Contains(log.String(), attempt.want) {
				t.Errorf("a 500 tells the operator nothing: request %s, cause %q is not in the log", id, attempt.want)
			}
		})
	}
}

func plainClient(t *testing.T) *http.Client {
	t.Helper()
	jar := &lastCookieJar{}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type lastCookieJar struct{ cookies []*http.Cookie }

func (jar *lastCookieJar) SetCookies(_ *url.URL, cookies []*http.Cookie) { jar.cookies = cookies }
func (jar *lastCookieJar) Cookies(*url.URL) []*http.Cookie               { return jar.cookies }

func TestHeadIsAnsweredLikeGet(t *testing.T) {
	handler := multipartHandler(t)
	for _, path := range []string{"/accounts/login/", "/accounts/signup/", "/accounts/password-reset/"} {
		get, head := httptest.NewRecorder(), httptest.NewRecorder()
		handler.ServeHTTP(get, httptest.NewRequest(http.MethodGet, path, nil))
		handler.ServeHTTP(head, httptest.NewRequest(http.MethodHead, path, nil))
		if head.Code != get.Code {
			t.Errorf("HEAD %s = %d, GET = %d", path, head.Code, get.Code)
		}
	}
}
