package orgs_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// orgs.ErrNotFound: "no row matched". An id that names no row, such as a
// mistyped path parameter, must get the same answer on both databases (the
// store's own member writes and RevokeInvitation already do this).
func TestIssue83MalformedIDsAreNotFoundOnBothDatabases(t *testing.T) {
	knownbug.Expect(t, 83, "invalid input syntax for type uuid: \"42\" (SQLSTATE 22P02), want ErrNotFound")
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") == "" {
		t.Skip("GODJANGO_TEST_DATABASE_URL is not set, and only PostgreSQL shows the bug")
	}
	for name, options := range map[string][]orgstest.Option{
		"sqlite":   nil,
		"postgres": {orgstest.Postgres()},
	} {
		t.Run(name, func(t *testing.T) {
			home := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				// An application passing the wrong string to the exported helper.
				current, _ := orgs.Current(request)
				orgs.RememberOrganization(request, current.Organization.Slug)
				response.WriteHeader(http.StatusOK)
			})
			env := orgstest.New(t, append(options, orgstest.WithHome(home))...)
			ctx := context.Background()
			olga := env.NewUser("olga")
			acme := env.CreateOrganization(olga, "Acme", "acme")

			_, err := env.Store.OrganizationByID(ctx, "42")
			if !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("OrganizationByID(42) = %v, want ErrNotFound", err)
			}
			_, err = env.Store.Membership(ctx, acme.ID, "42")
			if !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("Membership(acme, 42) = %v, want ErrNotFound", err)
			}

			browser := env.LoginAs(olga)
			if page := browser.Get("/o/acme/"); page.Status != http.StatusOK {
				t.Fatalf("setup: home = %d", page.Status)
			}
			if page := browser.Get("/"); page.Status != http.StatusSeeOther {
				t.Errorf("GET / with an unusable remembered organization = %d, want 303 to the personal organization", page.Status)
			}
		})
	}
}
