package web

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

// siteDatabases are the databases a test of stored state runs on.
func siteDatabases() map[string]func(*testing.T) *database.DB {
	databases := map[string]func(*testing.T) *database.DB{
		"sqlite": func(t *testing.T) *database.DB { return testdb.SQLite(t, auth.App) },
	}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		databases["postgres"] = func(t *testing.T) *database.DB { return testdb.Postgres(t, auth.App) }
	}
	return databases
}

func TestSigningInAndUpEndsEarlierResetLinks(t *testing.T) {
	for dialect, open := range siteDatabases() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			db := open(t)
			manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
			server := newSignupRealServer(t, db)
			fixture := siteBrowser(t, server)
			password := "long-enough-1"
			created, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "alice", Password: &password})
			if err != nil {
				t.Fatal(err)
			}
			tokens := auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour}
			before, err := manager.UserByID(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			token, err := tokens.Make(before)
			if err != nil {
				t.Fatal(err)
			}
			link := "/accounts/password-reset/" + base64.RawURLEncoding.EncodeToString([]byte(created.ID)) + "/" + token + "/"
			siteExpectStatus(t, fixture.get(t, link), http.StatusOK)

			csrf := fixture.csrfToken(t, "/accounts/login/")
			siteExpectStatus(t, fixture.postForm(t, "/accounts/login/", url.Values{
				"username": {"alice"}, "password": {password}, "csrf_token": {csrf},
			}), http.StatusSeeOther)
			siteExpectStatus(t, fixture.get(t, link), http.StatusBadRequest)
			signedIn, err := manager.UserByID(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if signedIn.LastLogin == nil {
				t.Fatal("last_login is not set by signing in")
			}

			// A password change signs the session in anew; it is not a login.
			csrf = fixture.csrfToken(t, "/accounts/password-change/")
			siteExpectStatus(t, fixture.postForm(t, "/accounts/password-change/", url.Values{
				"old_password": {password}, "new_password1": {"another-password-1"},
				"new_password2": {"another-password-1"}, "csrf_token": {csrf},
			}), http.StatusSeeOther)
			changed, err := manager.UserByID(ctx, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			if changed.LastLogin == nil || !changed.LastLogin.Equal(*signedIn.LastLogin) {
				t.Errorf("last_login after a password change = %v, want %v", changed.LastLogin, signedIn.LastLogin)
			}

			visitor := siteBrowser(t, server)
			csrf = visitor.csrfToken(t, "/accounts/signup/")
			siteExpectStatus(t, visitor.postForm(t, "/accounts/signup/", url.Values{
				"username": {"bob"}, "email": {"bob@example.com"},
				"password1": {password}, "password2": {password}, "csrf_token": {csrf},
			}), http.StatusSeeOther)
			users, err := manager.UsersByEmail(ctx, "bob@example.com")
			if err != nil || len(users) != 1 {
				t.Fatalf("users = %v, %v", users, err)
			}
			if users[0].LastLogin == nil {
				t.Error("last_login is not set by signing up")
			}
		})
	}
}

func TestNobodyIsSignedInWhenTheLoginCannotBeRecorded(t *testing.T) {
	for path, form := range map[string]url.Values{
		"/accounts/login/": {"username": {"alice"}, "password": {"correct"}},
		"/accounts/signup/": {
			"username": {"mallory"}, "email": {"mallory@example.com"},
			"password1": {"long-enough-1"}, "password2": {"long-enough-1"},
		},
	} {
		backend := siteBroken()
		backend.record = errors.New("read-only database")
		fixture := siteAccounts(t, backend, AuthHandlerConfig{})
		siteCaptureLog(t)
		form.Set("csrf_token", fixture.csrfToken(t, "/accounts/login/"))
		response := fixture.postForm(t, path, form)
		if cookie := optionalCookie(response.Cookies(), "godjango_session"); cookie != nil {
			t.Errorf("%s: a session was started", path)
		}
		siteExpectStatus(t, response, http.StatusInternalServerError)
		siteExpectStatus(t, fixture.get(t, "/protected"), http.StatusUnauthorized)
		if backend.recorded != 1 {
			t.Errorf("%s: RecordLogin ran %d times, want 1", path, backend.recorded)
		}
	}
}

func TestARefusedSignInRecordsNoLogin(t *testing.T) {
	backend := siteBroken()
	fixture := siteAccounts(t, backend, AuthHandlerConfig{})
	token := fixture.csrfToken(t, "/accounts/login/")
	siteExpectStatus(t, fixture.postForm(t, "/accounts/login/", url.Values{
		"username": {"alice"}, "password": {"wrong"}, "csrf_token": {token},
	}), http.StatusUnprocessableEntity)
	if backend.recorded != 0 {
		t.Errorf("RecordLogin ran %d times, want 0", backend.recorded)
	}
}

// siteBrowser is a new browser for a running server: its own cookies, and no
// redirect followed.
func siteBrowser(t *testing.T, server *httptest.Server) *authHTTPFixture {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &authHTTPFixture{t: t, server: server, client: client, headers: http.Header{}}
}

func siteExpectStatus(t *testing.T, response *http.Response, want int) {
	t.Helper()
	response.Body.Close()
	if response.StatusCode != want {
		t.Fatalf("%s %s = %d, want %d", response.Request.Method, response.Request.URL.Path, response.StatusCode, want)
	}
}
