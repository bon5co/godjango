package orgs_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// docs/organizations.md, "Invitations": "An invitation is usable only while its
// inviter could still issue it (S26a)." A deactivated user (is_active=false)
// cannot sign in, holds no permission (auth/permissions.go) and so cannot issue
// anything.
func TestDeactivatedInvitersInvitationIsNotUsable(t *testing.T) {
	dialects := []struct {
		name    string
		options []orgstest.Option
	}{{"sqlite", nil}}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects = append(dialects, struct {
			name    string
			options []orgstest.Option
		}{"postgres", []orgstest.Option{orgstest.Postgres()}})
	}
	for _, dialect := range dialects {
		for _, role := range []orgs.Role{orgs.RoleAdmin, orgs.RoleOwner} {
			t.Run(dialect.name+"/"+string(role), func(t *testing.T) {
				env := orgstest.New(t, dialect.options...)
				olga, bob, mallory := env.NewUser("olga"), env.NewUser("bob"), env.NewUser("mallory")
				acme := env.CreateOrganization(olga, "Acme", "acme")
				inviterRole := orgs.RoleAdmin
				if role == orgs.RoleOwner {
					inviterRole = orgs.RoleOwner
				}
				env.AddMember(acme, bob, inviterRole)
				bobBrowser := env.LoginAs(bob)
				created := bobBrowser.PostForm("/o/acme/invitations/", url.Values{
					"email": {"mallory@example.com"}, "role": {string(role)},
				})
				if created.Status != http.StatusCreated {
					t.Fatalf("setup: invite = %d, want 201", created.Status)
				}
				link := env.Invitations()[0].URL

				// The site operator deactivates the compromised account.
				if _, err := env.DB.Bun().NewRaw(
					"UPDATE auth_users SET is_active = ? WHERE id = ?", false, bob.ID,
				).Exec(context.Background()); err != nil {
					t.Fatal(err)
				}
				if page := bobBrowser.Get("/o/acme/"); page.Status != http.StatusUnauthorized {
					t.Fatalf("setup: deactivated bob still gets %d, want 401", page.Status)
				}

				accepted := env.LoginAs(mallory).PostForm(link, nil)
				if accepted.Status != http.StatusNotFound {
					t.Errorf("accepting the link of a deactivated inviter = %d, want 404", accepted.Status)
				}
				membership, err := env.Store.Membership(context.Background(), acme.ID, mallory.ID)
				if !errors.Is(err, orgs.ErrNotFound) {
					t.Errorf("mallory is now %q of acme through the deactivated user's link, want no membership", membership.Role)
				}
			})
		}
	}
}
