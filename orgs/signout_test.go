package orgs_test

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

// S15a: the default organization home and the organization list show a Sign out
// button, a form posting to /accounts/logout/ with the CSRF token.

const signOutAction = "/accounts/logout/"

// signOutForm returns the page's one Sign out form, failing the test when the
// page has none or more than one.
func signOutForm(t *testing.T, page *orgstest.Page) orgstest.Form {
	t.Helper()
	if page.Status != http.StatusOK {
		t.Fatalf("%s = %d, want 200", page.Path, page.Status)
	}
	var found []orgstest.Form
	for _, form := range page.Forms() {
		if form.Action == signOutAction {
			found = append(found, form)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s has %d forms posting to %s, want 1: %+v", page.Path, len(found), signOutAction, page.Forms())
	}
	form := found[0]
	if form.Method != "post" {
		t.Errorf("%s: sign out form method %q, want post", page.Path, form.Method)
	}
	if form.Submit != "Sign out" {
		t.Errorf("%s: sign out button %q, want Sign out", page.Path, form.Submit)
	}
	// The token is masked afresh on every response, so it is not compared with
	// another; that the form's own token is accepted is what the posting test
	// below proves.
	if form.Values.Get("csrf_token") == "" {
		t.Errorf("%s: sign out form has no csrf_token", page.Path)
	}
	return form
}

func TestSignOutButtonOnTheOrganizationHome(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	env.CreateOrganization(alice, "Acme", "acme")
	client := env.LoginAs(alice)
	for _, path := range []string{"/o/acme/", "/o/alice/"} {
		signOutForm(t, client.Get(path))
	}
}

func TestSignOutButtonOnTheOrganizationList(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	env.CreateOrganization(alice, "Acme", "acme")
	client := env.LoginAs(alice)
	signOutForm(t, client.Get("/orgs/"))
}

func TestSignOutButtonOnTheListOfAUserWithoutMemberships(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	if _, err := env.DB.Bun().NewRaw("DELETE FROM orgs_memberships WHERE user_id = ?", alice.ID).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	client := env.LoginAs(alice)
	page := client.Get("/orgs/")
	signOutForm(t, page)
	if _, found := page.LinkNamed("New organization"); !found {
		t.Errorf("the list lost its New organization link: %s", page.Text())
	}
}

func TestPostingTheSignOutButtonEndsTheSession(t *testing.T) {
	for _, path := range []string{"/o/acme/", "/orgs/"} {
		t.Run(path, func(t *testing.T) {
			env := orgstest.New(t)
			alice := env.NewUser("alice")
			env.CreateOrganization(alice, "Acme", "acme")
			client := env.LoginAs(alice)
			page := client.Get(path)
			form := signOutForm(t, page)

			out := client.Submit(form, nil)
			if out.Status != http.StatusSeeOther {
				t.Fatalf("sign out = %d, want 303", out.Status)
			}
			for _, after := range []string{"/orgs/", "/o/acme/", "/o/alice/"} {
				if again := client.Get(after); again.Status != http.StatusUnauthorized || again.ErrorCode() != "authentication_required" {
					t.Errorf("GET %s after signing out = %d %q, want 401 authentication_required", after, again.Status, again.ErrorCode())
				}
			}
		})
	}
}

func TestSignOutNeedsTheCSRFToken(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	client := env.LoginAs(alice)
	client.CSRFToken()
	if page := client.PostFormWithoutToken(signOutAction, url.Values{}); page.Status != http.StatusForbidden {
		t.Fatalf("sign out without a CSRF token = %d, want 403", page.Status)
	}
	if page := client.Get("/orgs/"); page.Status != http.StatusOK {
		t.Fatalf("the refused sign out ended the session: GET /orgs/ = %d", page.Status)
	}
}

func TestSignOutIsOnlyOnTheDefaultHome(t *testing.T) {
	custom := http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = response.Write([]byte("<html><head><title>Mine</title></head><body><h1>Mine</h1></body></html>"))
	})
	env := orgstest.New(t, orgstest.WithHome(custom))
	alice := env.NewUser("alice")
	env.CreateOrganization(alice, "Acme", "acme")
	client := env.LoginAs(alice)
	page := client.Get("/o/acme/")
	if page.Status != http.StatusOK || page.H1() != "Mine" {
		t.Fatalf("custom home = %d %q", page.Status, page.H1())
	}
	if len(page.Forms()) != 0 {
		t.Errorf("a replaced home carries the framework's forms: %+v", page.Forms())
	}
	// The list is the framework's page whatever the home is.
	signOutForm(t, client.Get("/orgs/"))
}
