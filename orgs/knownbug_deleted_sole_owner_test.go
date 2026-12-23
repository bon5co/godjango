package orgs_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// docs/organizations.md, "Role rules": "An organization always keeps at least
// one owner." The database may refuse the delete, delete the organization or
// hand it to somebody; it must not leave members in an organization nobody owns.
func TestIssue63DeletingTheSoleOwnerDoesNotLeaveAnOwnerlessOrganization(t *testing.T) {
	knownbug.Expect(t, 63, "and 0 owners")
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, options...)
			ctx := context.Background()
			olga, bob := env.NewUser("olga"), env.NewUser("bob")
			acme := env.CreateOrganization(olga, "Acme", "acme")
			env.AddMember(acme, bob, orgs.RoleAdmin)

			_, deleteErr := env.DB.Bun().NewRaw("DELETE FROM auth_users WHERE id = ?", olga.ID).Exec(ctx)
			t.Logf("delete of the sole owner's user row: %v", deleteErr)

			if _, err := env.Store.OrganizationByID(ctx, acme.ID); errors.Is(err, orgs.ErrNotFound) {
				return
			} else if err != nil {
				t.Fatal(err)
			}
			owners, err := env.Store.CountOwners(ctx, acme.ID)
			if err != nil {
				t.Fatal(err)
			}
			members, err := env.Store.Members(ctx, acme.ID)
			if err != nil {
				t.Fatal(err)
			}
			if owners == 0 {
				t.Fatalf("organization acme still exists with %d member(s) and 0 owners: nobody can delete it or grant owner again", len(members))
			}
		})
	}
}
