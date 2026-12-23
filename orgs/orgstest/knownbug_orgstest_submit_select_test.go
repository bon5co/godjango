package orgstest_test

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// orgstest.Client.Submit: "Submit posts a form of a page the way a browser
// would: the form's own values". A browser sends a <select>'s selected option.
func TestIssue76SubmitSendsTheSelectedOptionLikeABrowser(t *testing.T) {
	knownbug.Expect(t, 76, "submitting the role form unchanged = 422")
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, options...)
			olga, bob := env.NewUser("olga"), env.NewUser("bob")
			acme := env.CreateOrganization(olga, "Acme", "acme")
			env.AddMember(acme, bob, orgs.RoleAdmin)
			browser := env.LoginAs(olga)
			action := "/o/acme/members/" + bob.ID + "/role/"
			form, ok := browser.Get("/o/acme/members/").Form(action)
			if !ok {
				t.Fatalf("setup: no role form for bob")
			}
			// A browser would send role=admin, the option the page marks selected.
			if got := form.Values.Get("role"); got != "admin" {
				t.Errorf("form.Values[role] = %q, want %q (the selected option)", got, "admin")
			}
			page := browser.Submit(form, nil)
			if page.Status != http.StatusSeeOther {
				t.Errorf("submitting the role form unchanged = %d, want 303", page.Status)
			}
			membership, err := env.Store.Membership(context.Background(), acme.ID, bob.ID)
			if err != nil || membership.Role != orgs.RoleAdmin {
				t.Fatalf("bob = %+v, %v; want still admin", membership, err)
			}
		})
	}
}
