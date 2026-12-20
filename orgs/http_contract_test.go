package orgs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// The organization middleware and request API (S3, S3a, S5-S5c, S12, S15),
// served over HTTP with the full middleware chain on SQLite here and on
// PostgreSQL in the integration-tagged file.

func TestHTTPOnSQLite(t *testing.T) { runHTTPContract(t) }

// booksApp is a project app with organization routes (S5c) and a plain route.
type booksApp struct{}

func (booksApp) Name() string { return "books" }

func (booksApp) OrgRoutes(router chi.Router, _ web.RuntimeServices) {
	router.Get("/books/", func(response http.ResponseWriter, request *http.Request) {
		current, ok := orgs.Current(request)
		fmt.Fprintf(response, "current=%v org=%s role=%s user=%s", ok,
			current.Organization.Slug, current.Membership.Role, current.Membership.UserID)
	})
	router.With(orgs.RequirePermission("books.view_book")).Get("/view/", okHandler)
	router.With(orgs.RequirePermission("books.change_book")).Get("/change/", okHandler)
	router.With(orgs.RequirePermission("books.delete_book")).Get("/delete/", okHandler)
	router.With(orgs.RequirePermission(orgs.ChangeOrganization)).Get("/builtin/", okHandler)
	router.Get("/can/{permission}", func(response http.ResponseWriter, request *http.Request) {
		fmt.Fprintf(response, "%v", orgs.HasPermission(request, auth.Permission(chi.URLParam(request, "permission"))))
	})
}

// Routes is the app's ordinary route: outside any organization.
func (booksApp) Routes(router chi.Router) {
	router.Get("/books/", func(response http.ResponseWriter, request *http.Request) {
		_, current := orgs.Current(request)
		fmt.Fprintf(response, "outside current=%v can=%v", current,
			orgs.HasPermission(request, orgs.ViewOrganization))
	})
}

func okHandler(response http.ResponseWriter, _ *http.Request) { fmt.Fprint(response, "ok") }

var bookRoles = orgs.RolePermissions{
	Member: []auth.Permission{"books.view_book"},
	Admin:  []auth.Permission{"books.change_book"},
	Owner:  []auth.Permission{"books.delete_book"},
}

func runHTTPContract(t *testing.T, base ...orgstest.Option) {
	newEnv := func(t *testing.T, extra ...orgstest.Option) *orgstest.Env {
		t.Helper()
		return orgstest.New(t, append(append([]orgstest.Option{}, base...), extra...)...)
	}

	t.Run("S5 resolution order and identical refusals", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		env.CreateOrganization(alice, "Acme", "acme")

		// 1. No signed-in user: 401, whether or not the slug exists.
		anonymous := env.Anonymous()
		for _, path := range []string{"/o/acme/", "/o/missing/", "/o/acme/members/", "/o/acme/nothing-here/", "/o/UPPER/"} {
			page := anonymous.Get(path)
			if page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
				t.Errorf("anonymous %s = %d %q, want 401 authentication_required", path, page.Status, page.ErrorCode())
			}
		}

		// 2 and 3. Unknown slug and non-member answer with the same body.
		browser := env.LoginAs(bob)
		missing := browser.Get("/o/missing/")
		notMember := browser.Get("/o/acme/")
		if missing.Status != http.StatusNotFound || notMember.Status != http.StatusNotFound {
			t.Fatalf("missing = %d, non-member = %d, want 404 both", missing.Status, notMember.Status)
		}
		if missing.ErrorCode() != "not_found" || notMember.ErrorCode() != "not_found" {
			t.Fatalf("codes = %q, %q", missing.ErrorCode(), notMember.ErrorCode())
		}
		if withoutRequestID(t, missing.Body) != withoutRequestID(t, notMember.Body) {
			t.Fatalf("a non-member can tell the slug exists: %q vs %q", missing.Body, notMember.Body)
		}
		if missing.Header.Get("Content-Type") != notMember.Header.Get("Content-Type") {
			t.Fatal("content types differ between a missing and a hidden organization")
		}
		for _, path := range []string{"/o/acme/members/", "/o/acme/invitations/", "/o/acme/settings/", "/o/acme/anything/"} {
			if page := browser.Get(path); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("non-member %s = %d %q", path, page.Status, page.ErrorCode())
			}
		}

		// 4. A member gets the page.
		if page := env.LoginAs(alice).Get("/o/acme/"); page.Status != http.StatusOK {
			t.Fatalf("member = %d", page.Status)
		}
	})

	// RULING(Handler 2026-12-20): the current organization comes from the URL, /o/{slug}/...
	t.Run("S5a Current inside and outside /o/{slug}", func(t *testing.T) {
		env := newEnv(t, orgstest.WithApps(booksApp{}))
		alice := env.NewUser("alice")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		browser := env.LoginAs(alice)
		page := browser.Get("/o/acme/books/")
		want := "current=true org=acme role=owner user=" + alice.ID
		if page.Status != http.StatusOK || page.Body != want {
			t.Fatalf("inside = %d %q, want %q", page.Status, page.Body, want)
		}
		if got := browser.Get("/o/alice/books/").Body; !strings.Contains(got, "org=alice") {
			t.Fatalf("personal organization = %q", got)
		}
		outside := browser.Get("/books/")
		if outside.Status != http.StatusOK || outside.Body != "outside current=false can=false" {
			t.Fatalf("outside = %d %q", outside.Status, outside.Body)
		}
		_ = acme
	})

	t.Run("S5b membership is read on every request", func(t *testing.T) {
		env := newEnv(t, orgstest.WithApps(booksApp{}))
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)
		browser := env.LoginAs(bob)

		if page := browser.Get("/o/acme/books/"); !strings.Contains(page.Body, "role=admin") {
			t.Fatalf("admin = %q", page.Body)
		}
		if page := browser.Get("/o/acme/"); !hasLink(page, "Settings") {
			t.Fatal("an admin should see Settings")
		}
		// Demoted: the very next request has the new role.
		exec(t, env, "UPDATE orgs_memberships SET role = 'member' WHERE organization_id = ? AND user_id = ?", acme.ID, bob.ID)
		if page := browser.Get("/o/acme/books/"); !strings.Contains(page.Body, "role=member") {
			t.Fatalf("after demotion = %q", page.Body)
		}
		if page := browser.Get("/o/acme/"); hasLink(page, "Settings") {
			t.Fatal("a demoted member still sees Settings")
		}
		if page := browser.Get("/o/acme/builtin/"); page.Status != http.StatusForbidden {
			t.Fatalf("a demoted member reached an admin route: %d", page.Status)
		}
		// Removed: the very next request is a 404.
		exec(t, env, "DELETE FROM orgs_memberships WHERE organization_id = ? AND user_id = ?", acme.ID, bob.ID)
		for _, path := range []string{"/o/acme/", "/o/acme/books/", "/o/acme/members/"} {
			if page := browser.Get(path); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("removed member %s = %d %q", path, page.Status, page.ErrorCode())
			}
		}
		// Added back with a higher role: seen at once.
		env.AddMember(acme, bob, orgs.RoleOwner)
		if page := browser.Get("/o/acme/books/"); !strings.Contains(page.Body, "role=owner") {
			t.Fatalf("after promotion = %q", page.Body)
		}
	})

	t.Run("S5c organization routes live under /o/{slug} only, behind the middleware", func(t *testing.T) {
		env := newEnv(t, orgstest.WithApps(booksApp{}))
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		env.CreateOrganization(alice, "Acme", "acme")
		env.CreateOrganization(bob, "Beta", "beta")
		browser := env.LoginAs(alice)

		if page := browser.Get("/o/acme/books/"); page.Status != http.StatusOK || !strings.Contains(page.Body, "org=acme") {
			t.Fatalf("/o/acme/books/ = %d %q", page.Status, page.Body)
		}
		// The org route is not reachable as /books/: that is the app's own
		// plain route, which cannot see an organization.
		if page := browser.Get("/books/"); !strings.HasPrefix(page.Body, "outside current=false") {
			t.Fatalf("/books/ = %q", page.Body)
		}
		if page := env.Anonymous().Get("/o/acme/books/"); page.Status != http.StatusUnauthorized {
			t.Fatalf("anonymous = %d", page.Status)
		}
		// Another organization's route is not reachable through a slug the
		// user does not belong to.
		if page := browser.Get("/o/beta/books/"); page.Status != http.StatusNotFound {
			t.Fatalf("non-member = %d", page.Status)
		}
		// A project without any RouteProvider still mounts the sub-router.
		plain := newEnv(t)
		user := plain.NewUser("carol")
		if page := plain.LoginAs(user).Get("/o/carol/books/"); page.Status != http.StatusNotFound {
			t.Fatalf("a missing org route = %d, want 404", page.Status)
		}
	})

	t.Run("S3 HasPermission and S3a RequirePermission", func(t *testing.T) {
		env := newEnv(t, orgstest.WithApps(booksApp{}), orgstest.WithRoles(bookRoles))
		owner := env.NewUser("owner")
		admin := env.NewUser("admin")
		member := env.NewUser("member")
		stranger := env.NewUser("stranger")
		acme := env.CreateOrganization(owner, "Acme", "acme")
		env.AddMember(acme, admin, orgs.RoleAdmin)
		env.AddMember(acme, member, orgs.RoleMember)

		type outcome struct{ view, change, del, builtin int }
		// Status of each route per role: 200 when allowed, 403 when a member
		// without the permission, 404 when not a member at all.
		for _, test := range []struct {
			user *orgstest.User
			want outcome
		}{
			{owner, outcome{200, 200, 200, 200}},
			{admin, outcome{200, 200, 403, 200}},
			{member, outcome{200, 403, 403, 403}},
			{stranger, outcome{404, 404, 404, 404}},
		} {
			browser := env.LoginAs(test.user)
			got := outcome{
				browser.Get("/o/acme/view/").Status,
				browser.Get("/o/acme/change/").Status,
				browser.Get("/o/acme/delete/").Status,
				browser.Get("/o/acme/builtin/").Status,
			}
			if got != test.want {
				t.Errorf("%s: statuses %+v, want %+v", test.user.Username, got, test.want)
			}
		}
		if page := env.LoginAs(member).Get("/o/acme/delete/"); page.ErrorCode() != "permission_denied" {
			t.Errorf("refusal code = %q, want permission_denied", page.ErrorCode())
		}
		if page := env.LoginAs(stranger).Get("/o/acme/delete/"); page.ErrorCode() != "not_found" {
			t.Errorf("no-membership code = %q, want not_found", page.ErrorCode())
		}
		if page := env.Anonymous().Get("/o/acme/view/"); page.Status != http.StatusUnauthorized {
			t.Errorf("anonymous = %d", page.Status)
		}

		// HasPermission answers the same question without refusing anything.
		for _, test := range []struct {
			user       *orgstest.User
			permission string
			want       string
		}{
			{owner, "orgs.delete_organization", "true"},
			{owner, "books.delete_book", "true"},
			{owner, "books.unknown", "false"},
			{admin, "orgs.delete_organization", "false"},
			{admin, "orgs.invite_member", "true"},
			{admin, "books.view_book", "true"},
			{admin, "books.delete_book", "false"},
			{member, "orgs.view_member", "true"},
			{member, "orgs.invite_member", "false"},
			{member, "books.view_book", "true"},
			{member, "books.change_book", "false"},
		} {
			got := env.LoginAs(test.user).Get("/o/acme/can/" + test.permission).Body
			if got != test.want {
				t.Errorf("%s HasPermission(%s) = %s, want %s", test.user.Username, test.permission, got, test.want)
			}
		}
	})

	t.Run("S3 superuser and global permissions grant nothing inside an organization", func(t *testing.T) {
		env := newEnv(t, orgstest.WithApps(booksApp{}), orgstest.WithRoles(bookRoles))
		owner := env.NewUser("owner")
		root := env.NewSuperuser("root")
		acme := env.CreateOrganization(owner, "Acme", "acme")
		browser := env.LoginAs(root)

		// A superuser who is not a member cannot even see the organization.
		if page := browser.Get("/o/acme/"); page.Status != http.StatusNotFound {
			t.Fatalf("superuser non-member = %d, want 404", page.Status)
		}
		if page := browser.Get("/o/acme/view/"); page.Status != http.StatusNotFound {
			t.Fatalf("superuser on a permission route = %d, want 404", page.Status)
		}
		// As a plain member they hold exactly a member's permissions.
		env.AddMember(acme, root, orgs.RoleMember)
		if got := browser.Get("/o/acme/can/orgs.delete_organization").Body; got != "false" {
			t.Fatalf("superuser member HasPermission(delete) = %s", got)
		}
		if got := browser.Get("/o/acme/can/books.delete_book").Body; got != "false" {
			t.Fatalf("superuser member HasPermission(books.delete_book) = %s", got)
		}
		if page := browser.Get("/o/acme/builtin/"); page.Status != http.StatusForbidden {
			t.Fatalf("superuser member on an admin route = %d, want 403", page.Status)
		}
		// A global permission with the same name grants nothing either.
		member := env.NewUser("member")
		env.AddMember(acme, member, orgs.RoleMember)
		ctx := context.Background()
		if err := env.AuthStore.CreatePermission(ctx, orgs.ChangeOrganization); err != nil {
			t.Fatal(err)
		}
		if err := env.AuthStore.GrantUserPermission(ctx, member.ID, orgs.ChangeOrganization); err != nil {
			t.Fatal(err)
		}
		if page := env.LoginAs(member).Get("/o/acme/builtin/"); page.Status != http.StatusForbidden {
			t.Fatalf("a global permission opened an organization route: %d", page.Status)
		}
	})

	t.Run("S5 records the last-used organization and S12 root redirect", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		acme := env.CreateOrganization(alice, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleMember)

		// Anonymous: to the login page.
		if page := env.Anonymous().Get("/"); page.Status != http.StatusSeeOther || page.Location() != "/accounts/login/" {
			t.Fatalf("anonymous / = %d %q", page.Status, page.Location())
		}
		if page := env.Anonymous().GetHTMX("/"); page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/accounts/login/" {
			t.Fatalf("anonymous HTMX / = %d %q", page.Status, page.Header.Get("HX-Redirect"))
		}

		browser := env.LoginAs(alice)
		// Nothing opened yet: the personal organization.
		if page := browser.Get("/"); page.Status != http.StatusSeeOther || page.Location() != "/o/alice/" {
			t.Fatalf("fresh / = %d %q", page.Status, page.Location())
		}
		// Opening an organization makes it the last-used one.
		browser.Get("/o/acme/")
		if page := browser.Get("/"); page.Location() != "/o/acme/" {
			t.Fatalf("after opening acme / = %q", page.Location())
		}
		browser.Get("/o/alice/")
		if page := browser.Get("/"); page.Location() != "/o/alice/" {
			t.Fatalf("after opening alice / = %q", page.Location())
		}
		if page := browser.GetHTMX("/"); page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/o/alice/" {
			t.Fatalf("HTMX / = %d %q", page.Status, page.Header.Get("HX-Redirect"))
		}
		// A refused request does not change it.
		browser.Get("/o/acme/")
		other := env.CreateOrganization(bob, "Other", "other")
		browser.Get("/o/other/")
		if page := browser.Get("/"); page.Location() != "/o/acme/" {
			t.Fatalf("a 404 changed the last-used organization: %q", page.Location())
		}
		_ = other

		// Still a member? If not, the personal organization.
		exec(t, env, "DELETE FROM orgs_memberships WHERE organization_id = ? AND user_id = ?", acme.ID, alice.ID)
		if page := browser.Get("/"); page.Location() != "/o/alice/" {
			t.Fatalf("after losing membership / = %q", page.Location())
		}
		// The last-used organization is per session.
		bobBrowser := env.LoginAs(bob)
		bobBrowser.Get("/o/acme/")
		if page := bobBrowser.Get("/"); page.Location() != "/o/acme/" {
			t.Fatalf("bob / = %q", page.Location())
		}
		if page := env.LoginAs(bob).Get("/"); page.Location() != "/o/bob/" {
			t.Fatalf("bob's second session / = %q, want his personal organization", page.Location())
		}
	})

	t.Run("S12 a user with no personal organization lands on the list", func(t *testing.T) {
		env := newEnv(t)
		// Created before organizations were enabled: no hook on this store.
		legacy, err := auth.NewManager(auth.NewBunStore(env.DB), auth.NewPasswordHasher()).
			CreateUser(context.Background(), auth.CreateUserOptions{Username: "legacy"})
		if err != nil {
			t.Fatal(err)
		}
		browser := env.LoginAs(&orgstest.User{User: legacy})
		if page := browser.Get("/"); page.Status != http.StatusSeeOther || page.Location() != "/orgs/" {
			t.Fatalf("/ = %d %q", page.Status, page.Location())
		}
	})

	t.Run("S15 organization home", func(t *testing.T) {
		env := newEnv(t)
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		carol := env.NewUser("carol")
		acme := env.CreateOrganization(alice, "Acme <Corp>", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)
		env.AddMember(acme, carol, orgs.RoleMember)

		for _, test := range []struct {
			user     *orgstest.User
			role     string
			settings bool
		}{
			{alice, "owner", true}, {bob, "admin", true}, {carol, "member", false},
		} {
			page := env.LoginAs(test.user).Get("/o/acme/")
			if page.Status != http.StatusOK {
				t.Fatalf("%s: status %d", test.user.Username, page.Status)
			}
			if page.Title() != "Acme <Corp>" || page.H1() != "Acme <Corp>" {
				t.Errorf("%s: title %q h1 %q, want the organization name", test.user.Username, page.Title(), page.H1())
			}
			if !strings.Contains(page.Text(), "Your role: "+test.role) {
				t.Errorf("%s: the page does not show the role %q: %q", test.user.Username, test.role, page.Text())
			}
			links := map[string]string{}
			for _, link := range page.Links() {
				links[link.Text] = link.Href
			}
			if links["Members"] != "/o/acme/members/" || links["All organizations"] != "/orgs/" {
				t.Errorf("%s: links = %v", test.user.Username, links)
			}
			if _, has := links["Settings"]; has != test.settings || (has && links["Settings"] != "/o/acme/settings/") {
				t.Errorf("%s: Settings link present=%v, want %v (links %v)", test.user.Username, has, test.settings, links)
			}
			if cache := page.Header.Get("Cache-Control"); cache != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", cache)
			}
			if strings.Contains(page.Body, "Acme <Corp>") {
				t.Error("the organization name is not escaped in the page")
			}
		}
		personal := env.LoginAs(alice).Get("/o/alice/")
		if !strings.Contains(personal.Text(), "personal organization") {
			t.Errorf("personal home = %q", personal.Text())
		}
	})

	t.Run("the other slices' routes are registered behind the middleware", func(t *testing.T) {
		env := newEnv(t)
		owner := env.NewUser("owner")
		admin := env.NewUser("admin")
		member := env.NewUser("member")
		acme := env.CreateOrganization(owner, "Acme", "acme")
		env.AddMember(acme, admin, orgs.RoleAdmin)
		env.AddMember(acme, member, orgs.RoleMember)

		if page := env.Anonymous().Get("/orgs/"); page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous /orgs/ = %d %q", page.Status, page.ErrorCode())
		}
		if page := env.LoginAs(member).Get("/orgs/"); page.Status != http.StatusOK || page.Title() != "Organizations" || page.H1() != "Organizations" {
			t.Errorf("/orgs/ = %d %q", page.Status, page.Title())
		}
		for _, user := range []*orgstest.User{owner, admin, member} {
			if page := env.LoginAs(user).Get("/o/acme/members/"); page.Status != http.StatusOK || page.Title() != "Members" || page.H1() != "Members" {
				t.Errorf("%s /o/acme/members/ = %d %q", user.Username, page.Status, page.Title())
			}
		}
		for _, test := range []struct {
			user *orgstest.User
			want int
		}{{owner, 200}, {admin, 200}, {member, 403}} {
			page := env.LoginAs(test.user).Get("/o/acme/invitations/")
			if page.Status != test.want {
				t.Errorf("%s /o/acme/invitations/ = %d, want %d", test.user.Username, page.Status, test.want)
			}
			if test.want == 200 && (page.Title() != "Invitations" || page.H1() != "Invitations") {
				t.Errorf("invitations title %q", page.Title())
			}
			if test.want == 403 && page.ErrorCode() != "permission_denied" {
				t.Errorf("invitations refusal code %q", page.ErrorCode())
			}
		}
		if page := env.LoginAs(owner).Get("/o/other/members/"); page.Status != http.StatusNotFound {
			t.Errorf("unknown organization members page = %d", page.Status)
		}
	})

	t.Run("a project can replace the organization home and it stays behind the middleware", func(t *testing.T) {
		replacement := http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			current, ok := orgs.Current(request)
			fmt.Fprintf(response, "custom home of %s (%v)", current.Organization.Name, ok)
		})
		env := newEnv(t, orgstest.WithHome(replacement))
		alice := env.NewUser("alice")
		bob := env.NewUser("bob")
		env.CreateOrganization(alice, "Acme", "acme")

		if page := env.LoginAs(alice).Get("/o/acme/"); page.Status != http.StatusOK || page.Body != "custom home of Acme (true)" {
			t.Fatalf("replacement = %d %q", page.Status, page.Body)
		}
		if page := env.LoginAs(bob).Get("/o/acme/"); page.Status != http.StatusNotFound {
			t.Fatalf("non-member of a replaced home = %d", page.Status)
		}
		if page := env.Anonymous().Get("/o/acme/"); page.Status != http.StatusUnauthorized {
			t.Fatalf("anonymous at a replaced home = %d", page.Status)
		}
		// Other organization pages are untouched.
		if page := env.LoginAs(alice).Get("/o/acme/members/"); page.Title() != "Members" {
			t.Fatalf("members page = %q", page.Title())
		}
	})
}

func withoutRequestID(t *testing.T, body string) string {
	t.Helper()
	var decoded map[string]string
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		t.Fatalf("body %q is not JSON: %v", body, err)
	}
	delete(decoded, "request_id")
	encoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func hasLink(page *orgstest.Page, text string) bool {
	_, ok := page.LinkNamed(text)
	return ok
}

func exec(t *testing.T, env *orgstest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.DB.Bun().NewRaw(query, args...).Exec(context.Background()); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}
