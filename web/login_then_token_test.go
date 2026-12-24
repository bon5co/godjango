package web

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
)

func TestATokenMadeAfterSigningInStaysValid(t *testing.T) {
	for dialect, migrated := range siteMigrated() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			// An application's own one-time link, for example to confirm the
			// address of who just arrived.
			tokens := auth.ResetTokenGenerator{Secret: []byte("confirm-address"), Timeout: time.Hour}
			var token string
			var services RuntimeServices
			site := siteOf(t, migrated(t))
			site.Routes = func(router chi.Router, given RuntimeServices) error {
				services = given
				router.Get("/arrive", func(response http.ResponseWriter, request *http.Request) {
					user, err := given.AuthStore.UserByUsername(request.Context(), "alice")
					if err == nil {
						err = given.Login(request, user)
					}
					if err == nil {
						token, err = tokens.Make(user)
					}
					if err != nil {
						http.Error(response, err.Error(), http.StatusTeapot)
						return
					}
					response.WriteHeader(http.StatusNoContent)
				})
				return nil
			}
			server := siteStart(t, site, "127.0.0.1:0")
			if _, err := services.Users.CreateUser(ctx, auth.CreateUserOptions{Username: "alice"}); err != nil {
				t.Fatal(err)
			}
			response, body := siteGet(t, siteVisitor(t), server.base+"/arrive")
			if response.StatusCode != http.StatusNoContent {
				t.Fatalf("GET /arrive = %d %q", response.StatusCode, body)
			}
			stored, err := services.AuthStore.UserByUsername(ctx, "alice")
			if err != nil {
				t.Fatal(err)
			}
			if !tokens.Check(stored, token) {
				t.Errorf("the token made after Login is refused: last_login is now %v", stored.LastLogin)
			}
		})
	}
}
