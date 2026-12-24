package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"
)

// An application creates an account and signs it in within one transaction.
// The login is recorded with the session, after the transaction has ended, so
// the account is there to record it on; when the transaction is rolled back it
// is not, and nobody is signed in.
func TestLoginOfAUserMadeInTheSameTransaction(t *testing.T) {
	undo := errors.New("the invitation was used up")
	for dialect, migrated := range siteMigrated() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			logged := siteCaptureLog(t)
			var services RuntimeServices
			site := siteOf(t, migrated(t))
			site.Routes = func(router chi.Router, given RuntimeServices) error {
				services = given
				enter := func(username string, outcome error) http.HandlerFunc {
					return func(response http.ResponseWriter, request *http.Request) {
						err := given.AuthStore.RunInTx(request.Context(), func(ctx context.Context, store *auth.BunStore) error {
							user, err := auth.NewManager(store, auth.NewPasswordHasher()).
								CreateUser(ctx, auth.CreateUserOptions{Username: username})
							if err != nil {
								return err
							}
							if err := given.Login(request, user); err != nil {
								return err
							}
							return outcome
						})
						if err != nil && !errors.Is(err, undo) {
							http.Error(response, err.Error(), http.StatusTeapot)
							return
						}
						response.WriteHeader(http.StatusNoContent)
					}
				}
				router.Get("/join", enter("alice", nil))
				router.Get("/join-undone", enter("mallory", undo))
				// database.RunInTx as well, around a user that is there.
				router.Get("/again", func(response http.ResponseWriter, request *http.Request) {
					user, ok := CurrentUser(request)
					if !ok {
						http.Error(response, "nobody", http.StatusTeapot)
						return
					}
					if err := database.RunInTx(request.Context(), given.Database, func(context.Context, bun.Tx) error {
						return given.Login(request, user)
					}); err != nil {
						http.Error(response, err.Error(), http.StatusTeapot)
						return
					}
					response.WriteHeader(http.StatusNoContent)
				})
				router.Get("/who", func(response http.ResponseWriter, request *http.Request) {
					if user, ok := CurrentUser(request); ok {
						_, _ = response.Write([]byte(user.Username))
					}
				})
				return nil
			}
			server := siteStart(t, site, "127.0.0.1:0")
			sessions := func() (count int) {
				t.Helper()
				if err := services.Database.Bun().NewRaw("SELECT count(*) FROM auth_sessions").Scan(ctx, &count); err != nil {
					t.Fatal(err)
				}
				return count
			}

			visitor := siteVisitor(t)
			// A sign-in that waits for the connection of its own transaction
			// never answers.
			visitor.Timeout = time.Minute
			response, body := siteGet(t, visitor, server.base+"/join-undone")
			if response.StatusCode != http.StatusInternalServerError || !strings.Contains(body, "session_unavailable") {
				t.Errorf("a sign-in of a user that was rolled back = %d %q, want 500 session_unavailable", response.StatusCode, body)
			}
			if len(response.Cookies()) != 0 || sessions() != 0 {
				t.Errorf("it set %v and left %d sessions", response.Cookies(), sessions())
			}
			if got := strings.Count(logged.String(), "code=session_unavailable"); got != 1 {
				t.Errorf("the failure was logged %d times:\n%s", got, logged)
			}

			if response, body := siteGet(t, visitor, server.base+"/join"); response.StatusCode != http.StatusNoContent {
				t.Fatalf("GET /join = %d %q", response.StatusCode, body)
			}
			first, err := services.AuthStore.UserByUsername(ctx, "alice")
			if err != nil || first.LastLogin == nil {
				t.Fatalf("alice after signing in: %+v, %v, want a last login", first, err)
			}
			if _, body := siteGet(t, visitor, server.base+"/who"); body != "alice" || sessions() != 1 {
				t.Errorf("the next request is of %q with %d sessions, want alice and 1", body, sessions())
			}

			if response, body := siteGet(t, visitor, server.base+"/again"); response.StatusCode != http.StatusNoContent {
				t.Fatalf("GET /again = %d %q", response.StatusCode, body)
			}
			second, err := services.AuthStore.UserByUsername(ctx, "alice")
			if err != nil || second.LastLogin == nil || !second.LastLogin.After(*first.LastLogin) {
				t.Errorf("signing in again left last_login at %v, was %v, %v", second.LastLogin, first.LastLogin, err)
			}
		})
	}
}
