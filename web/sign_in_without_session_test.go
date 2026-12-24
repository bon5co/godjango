package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
)

// last_login ends the reset links sent before it, so it is written only when
// somebody can be signed in.
func TestSigningInWithoutASessionRecordsNoLogin(t *testing.T) {
	for dialect, migrated := range siteMigrated() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			logged := siteCaptureLog(t)
			var services RuntimeServices
			site := siteOf(t, migrated(t))
			// No session middleware, as under a stateless prefix.
			site.Middleware = func(SiteServices) []Middleware {
				return []Middleware{RequestID(), Recover()}
			}
			site.Routes = func(router chi.Router, given RuntimeServices) error {
				services = given
				router.Get("/enter", func(response http.ResponseWriter, request *http.Request) {
					user, err := given.AuthStore.UserByUsername(request.Context(), "alice")
					if err != nil {
						serverError(response, request, "auth_unavailable", err)
						return
					}
					if err := given.Login(request, user); err != nil {
						http.Error(response, err.Error(), http.StatusTeapot)
					}
				})
				return nil
			}
			server := siteStart(t, site, "127.0.0.1:0")
			password := "long-enough-1"
			created, err := services.Users.CreateUser(ctx, auth.CreateUserOptions{Username: "alice", Password: &password})
			if err != nil {
				t.Fatal(err)
			}
			noLogin := func(username string) {
				t.Helper()
				user, err := services.AuthStore.UserByUsername(ctx, username)
				if err != nil {
					t.Fatal(err)
				}
				if user.LastLogin != nil {
					t.Errorf("last_login of %s = %v, want none", username, user.LastLogin)
				}
			}
			post := func(path string, form url.Values) {
				t.Helper()
				response, err := siteVisitor(t).PostForm(server.base+path, form)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), `"code":"session_unavailable"`) {
					t.Errorf("POST %s = %d %s, want 500 session_unavailable", path, response.StatusCode, body)
				}
				if len(response.Cookies()) != 0 {
					t.Errorf("POST %s sets %v", path, response.Cookies())
				}
			}

			post("/accounts/login/", url.Values{"username": {"alice"}, "password": {password}})
			noLogin("alice")
			post("/accounts/signup/", url.Values{
				"username": {"mallory"}, "email": {"mallory@example.com"},
				"password1": {password}, "password2": {password},
			})
			if _, err := services.AuthStore.UserByUsername(ctx, "mallory"); !errors.Is(err, auth.ErrUserNotFound) {
				t.Errorf("the account of a sign-up without a session: %v, want none made", err)
			}
			post("/accounts/logout/", url.Values{})
			if response, body := siteGet(t, siteVisitor(t), server.base+"/enter"); response.StatusCode != http.StatusTeapot {
				t.Errorf("Login of the services = %d %q, want an error", response.StatusCode, body)
			}
			noLogin("alice")
			if got := strings.Count(logged.String(), "code=session_unavailable"); got != 3 {
				t.Errorf("%d answers were logged, want 3:\n%s", got, logged)
			}

			stored, err := services.Users.UserByID(ctx, created.ID)
			if err != nil || stored.LastLogin != nil {
				t.Errorf("last_login = %v, %v, want none", stored, err)
			}
		})
	}
}
