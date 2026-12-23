package orgs_test

import (
	"net/http"
	"os"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// docs/organizations.md, "Pages" and "Settings": the settings page has the slug,
// a name form and, for an owner of a non-personal organization, the delete form.
// An HTMX GET (hx-boost, history restore) of every other organization page
// returns that page's whole content.
func TestIssue59HTMXGetOfSettingsReturnsTheWholePage(t *testing.T) {
	knownbug.Expect(t, 59, "the delete form is missing")
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, options...)
			olga := env.NewUser("olga")
			env.CreateOrganization(olga, "Acme", "acme")
			page := env.LoginAs(olga).GetHTMX("/o/acme/settings/")
			if page.Status != http.StatusOK {
				t.Fatalf("status = %d", page.Status)
			}
			if page.H1() != "Settings" {
				t.Errorf("h1 = %q, want Settings", page.H1())
			}
			if !page.Contains("Slug: acme") {
				t.Errorf("the slug is missing")
			}
			if _, ok := page.Form("/o/acme/delete/"); !ok {
				t.Errorf("the delete form is missing; body: %s", page.Body)
			}
		})
	}
}
