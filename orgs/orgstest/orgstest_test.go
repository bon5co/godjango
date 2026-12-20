package orgstest_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestKitCreatesUsersWithPersonalOrganizationsAndLogsThemIn(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	personal := env.PersonalOrganization(alice)
	if personal.Slug != "alice" || !personal.IsPersonal() {
		t.Fatalf("personal organization = %+v", personal)
	}
	if alice.Email != "alice@example.com" {
		t.Fatalf("email = %q", alice.Email)
	}

	anonymous := env.Anonymous()
	if page := anonymous.Get("/"); page.Status != http.StatusSeeOther || page.Location() != "/accounts/login/" {
		t.Fatalf("anonymous GET / = %d %q", page.Status, page.Location())
	}
	browser := env.LoginAs(alice)
	if page := browser.Get("/"); page.Status != http.StatusSeeOther || page.Location() != "/o/alice/" {
		t.Fatalf("signed-in GET / = %d %q", page.Status, page.Location())
	}
	page := browser.Get("/o/alice/")
	if page.Status != http.StatusOK || page.Title() != "alice" || page.H1() != "alice" {
		t.Fatalf("home = %d title %q h1 %q", page.Status, page.Title(), page.H1())
	}
	if browser.Cookie("godjango_session") == "" {
		t.Fatal("the signed-in client has no session cookie")
	}
}

func TestKitPostsFormsWithAndWithoutTheCSRFToken(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUserWithPassword("alice", "correct horse battery")
	browser := env.Anonymous()

	login := browser.Get("/accounts/login/")
	form, ok := login.Form("/accounts/login/")
	if !ok || form.Values.Get("csrf_token") == "" {
		t.Fatalf("login form = %+v, %v", form, ok)
	}
	if got := strings.Join(form.Fields, ","); got != "username,password" {
		t.Fatalf("visible login fields = %q", got)
	}
	if _, hidden := form.Values["next"]; !hidden {
		t.Fatalf("hidden next field missing from %v", form.Values)
	}
	if page := browser.PostFormWithoutToken("/accounts/login/", url.Values{
		"username": {"alice"}, "password": {alice.Password},
	}); page.Status != http.StatusForbidden || page.ErrorCode() != "csrf_failed" {
		t.Fatalf("a POST without a token = %d %q", page.Status, page.ErrorCode())
	}
	if page := browser.PostForm("/accounts/login/", url.Values{
		"username": {"alice"}, "password": {"wrong"},
	}); page.Status != http.StatusUnprocessableEntity {
		t.Fatalf("wrong password = %d", page.Status)
	}
	page := browser.Submit(form, url.Values{"username": {"alice"}, "password": {alice.Password}})
	if page.Status != http.StatusSeeOther || page.Location() != "/" {
		t.Fatalf("submitting the rendered form = %d %q", page.Status, page.Location())
	}
	if got := browser.Get("/"); got.Location() != "/o/alice/" {
		t.Fatalf("after login GET / = %q", got.Location())
	}

	htmx := env.Anonymous()
	response := htmx.PostFormHTMX("/accounts/login/", url.Values{"username": {"alice"}, "password": {alice.Password}})
	if response.Status != http.StatusNoContent || response.Header.Get("HX-Redirect") != "/" {
		t.Fatalf("HTMX login = %d %q", response.Status, response.Header.Get("HX-Redirect"))
	}
}

func TestKitOrganizationHelpersAndInvitationRecorder(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	bob := env.NewUser("bob")
	acme := env.CreateOrganization(alice, "Acme Corp", "")
	if acme.Slug != "acme-corp" {
		t.Fatalf("derived slug = %q", acme.Slug)
	}
	env.AddMember(acme, bob, orgs.RoleAdmin)
	if page := env.LoginAs(bob).Get("/o/acme-corp/"); page.Status != http.StatusOK || !strings.Contains(page.Text(), "Your role: admin") {
		t.Fatalf("bob's view = %d %q", page.Status, page.Text())
	}
	if got := env.Invitations(); len(got) != 0 {
		t.Fatalf("invitations = %v", got)
	}
}

func TestParserReadsTheMarkupTheFrameworkProduces(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	page := env.LoginAs(alice).Get("/o/alice/")
	links := page.Links()
	var texts []string
	for _, link := range links {
		texts = append(texts, link.Text+"="+link.Href)
	}
	want := "Members=/o/alice/members/,Settings=/o/alice/settings/,All organizations=/orgs/"
	if got := strings.Join(texts, ","); !strings.Contains(got, want) {
		t.Fatalf("links = %q, want it to contain %q", got, want)
	}
	if page.ByTestID("nothing") != nil {
		t.Fatal("ByTestID found an element that is not there")
	}
	if page.Document().First("main") == nil {
		t.Fatal("no <main> element parsed")
	}
}
