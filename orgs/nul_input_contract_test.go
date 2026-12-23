package orgs_test

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

// A NUL byte in a form field or a path is junk input, not a server error. Bun
// refuses to build a query around one, so a value that reaches the database
// unchecked answers 500; every page has to turn it away before that.
func TestNULInputOnSQLite(t *testing.T) { runNULInputContract(t) }

func runNULInputContract(t *testing.T, options ...orgstest.Option) {
	env := orgstest.New(t, options...)
	env.NewUserWithPassword("root", "correct horse")
	alice := env.NewUser("alice")
	env.CreateOrganization(alice, "Acme", "acme")
	anonymous, browser := env.Anonymous(), env.LoginAs(alice)
	uid := base64.RawURLEncoding.EncodeToString([]byte("a\x00b"))
	account := func(username, email string) url.Values {
		return url.Values{"username": {username}, "email": {email}, "password1": {"long-enough-1"}, "password2": {"long-enough-1"}}
	}

	for _, test := range []struct {
		name string
		page *orgstest.Page
		want int
	}{
		{"login", anonymous.PostForm("/accounts/login/", url.Values{"username": {"ro\x00ot"}, "password": {"correct horse"}}), http.StatusUnprocessableEntity},
		{"signup username", anonymous.PostForm("/accounts/signup/", account("b\x00b", "b@example.com")), http.StatusUnprocessableEntity},
		{"signup email", anonymous.PostForm("/accounts/signup/", account("carl", "b\x00b@example.com")), http.StatusUnprocessableEntity},
		{"password reset email", anonymous.PostForm("/accounts/password-reset/", url.Values{"email": {"b\x00b@example.com"}}), http.StatusUnprocessableEntity},
		{"password reset link", anonymous.Get("/accounts/password-reset/" + uid + "/x-y/"), http.StatusBadRequest},
		{"organization slug", browser.Get("/o/ac%00me/"), http.StatusNotFound},
		{"create, name", browser.PostForm("/orgs/new/", url.Values{"name": {"A\x00B"}}), http.StatusUnprocessableEntity},
		{"create, slug", browser.PostForm("/orgs/new/", url.Values{"name": {"AB"}, "slug": {"a\x00b"}}), http.StatusUnprocessableEntity},
		{"rename", browser.PostForm("/o/acme/settings/", url.Values{"name": {"\x00"}}), http.StatusUnprocessableEntity},
		{"delete confirmation", browser.PostForm("/o/acme/delete/", url.Values{"confirm": {"ac\x00me"}}), http.StatusUnprocessableEntity},
		{"member role", browser.PostForm("/o/acme/members/a%00b/role/", url.Values{"role": {"admin"}}), http.StatusNotFound},
		{"member removal", browser.PostForm("/o/acme/members/a%00b/remove/", url.Values{}), http.StatusNotFound},
		{"invitation email", browser.PostForm("/o/acme/invitations/", url.Values{"email": {"a\x00b@example.com"}, "role": {"member"}}), http.StatusUnprocessableEntity},
		{"invitation role", browser.PostForm("/o/acme/invitations/", url.Values{"email": {"ab@example.com"}, "role": {"mem\x00ber"}}), http.StatusUnprocessableEntity},
		{"invitation revocation", browser.PostForm("/o/acme/invitations/a%00b/revoke/", url.Values{}), http.StatusNotFound},
		{"invitation token", browser.Get("/invitations/a%00b/"), http.StatusNotFound},
	} {
		if test.page.Status != test.want {
			t.Errorf("%s with a NUL byte = %d, want %d", test.name, test.page.Status, test.want)
		}
	}
}
