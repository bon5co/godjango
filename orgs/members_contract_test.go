package orgs_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// The members slice (S18-S21 and the role rules S3b-S3e on every route),
// served over HTTP with the full middleware chain on SQLite here and on
// PostgreSQL in the integration-tagged file.

func TestMembersOnSQLite(t *testing.T) { runMembersContract(t, 4) }

const (
	membersOwnerRole  = orgs.RoleOwner
	membersAdminRole  = orgs.RoleAdmin
	membersMemberRole = orgs.RoleMember

	membersLastOwnerText     = "An organization must keep at least one owner."
	membersPersonalRoleText  = "The personal owner's role cannot change."
	membersPersonalRemoveTxt = "The personal owner cannot be removed."
	membersPersonalLeaveText = "You cannot leave your personal organization."
	membersInvalidRoleText   = "Select a valid role."
)

// membersProbeApp has one route outside /o/ that reports the session's
// last-used organization, so a test can see the session itself rather than
// where GET / happens to redirect.
type membersProbeApp struct{}

func (membersProbeApp) Name() string { return "membersprobe" }

func (membersProbeApp) Routes(router chi.Router) {
	router.Get("/__members/last", func(response http.ResponseWriter, request *http.Request) {
		id, ok := orgs.LastOrganizationID(request)
		fmt.Fprintf(response, "%v|%s", ok, id)
	})
}

type membersEntry struct {
	Name string
	Role orgs.Role
}

func membersAs(name string, role orgs.Role) membersEntry { return membersEntry{Name: name, Role: role} }

// membersFixture builds organizations with exactly the members a case needs.
type membersFixture struct {
	t     *testing.T
	env   *orgstest.Env
	users map[string]*orgstest.User
	count int
}

func newMembersFixture(t *testing.T, options ...orgstest.Option) *membersFixture {
	t.Helper()
	return &membersFixture{
		t:     t,
		env:   orgstest.New(t, append([]orgstest.Option{orgstest.WithApps(membersProbeApp{})}, options...)...),
		users: map[string]*orgstest.User{},
	}
}

func (fixture *membersFixture) user(name string) *orgstest.User {
	fixture.t.Helper()
	if user, ok := fixture.users[name]; ok {
		return user
	}
	user := fixture.env.NewUser(name)
	fixture.users[name] = user
	return user
}

// organization creates a non-personal organization. The first owner listed
// creates it; everyone else is added with the role given.
func (fixture *membersFixture) organization(entries ...membersEntry) orgs.Organization {
	fixture.t.Helper()
	fixture.count++
	creator := -1
	for index, entry := range entries {
		if entry.Role == orgs.RoleOwner {
			creator = index
			break
		}
	}
	if creator < 0 {
		fixture.t.Fatal("an organization needs an owner")
	}
	slug := fmt.Sprintf("org%d", fixture.count)
	organization := fixture.env.CreateOrganization(fixture.user(entries[creator].Name), "Organization "+slug, slug)
	for index, entry := range entries {
		if index != creator {
			fixture.env.AddMember(organization, fixture.user(entry.Name), entry.Role)
		}
	}
	return organization
}

func (fixture *membersFixture) role(organization orgs.Organization, user *orgstest.User) (orgs.Role, bool) {
	fixture.t.Helper()
	membership, err := fixture.env.Store.Membership(context.Background(), organization.ID, user.ID)
	if err != nil {
		return "", false
	}
	return membership.Role, true
}

func (fixture *membersFixture) owners(organization orgs.Organization) int {
	fixture.t.Helper()
	owners, err := fixture.env.Store.CountOwners(context.Background(), organization.ID)
	if err != nil {
		fixture.t.Fatal(err)
	}
	return owners
}

func (fixture *membersFixture) wantRole(organization orgs.Organization, user *orgstest.User, want orgs.Role) {
	fixture.t.Helper()
	if got, ok := fixture.role(organization, user); !ok || got != want {
		fixture.t.Errorf("%s in %s: role = %q (member %v), want %q", user.Username, organization.Slug, got, ok, want)
	}
}

func (fixture *membersFixture) wantGone(organization orgs.Organization, user *orgstest.User) {
	fixture.t.Helper()
	if got, ok := fixture.role(organization, user); ok {
		fixture.t.Errorf("%s is still a member of %s as %q", user.Username, organization.Slug, got)
	}
}

func membersPath(organization orgs.Organization) string {
	return "/o/" + organization.Slug + "/members/"
}
func membersRolePath(organization orgs.Organization, user *orgstest.User) string {
	return membersPath(organization) + user.ID + "/role/"
}
func membersRemovePath(organization orgs.Organization, user *orgstest.User) string {
	return membersPath(organization) + user.ID + "/remove/"
}
func membersLeavePath(organization orgs.Organization) string {
	return "/o/" + organization.Slug + "/leave/"
}

// membersAlert returns the text of every alert block of a page.
func membersAlert(page *orgstest.Page) string {
	var texts []string
	for _, node := range page.Document().Find(func(node *orgstest.Node) bool { return node.Attr("role") == "alert" }) {
		texts = append(texts, node.Text())
	}
	return strings.Join(texts, " | ")
}

// membersRows returns the data-testid of every member row, in page order.
func membersRows(page *orgstest.Page) []string {
	var rows []string
	for _, row := range page.Document().FindTag("tr") {
		if id := row.Attr("data-testid"); id != "" {
			rows = append(rows, id)
		}
	}
	return rows
}

// membersControls is what a member row offers the viewer.
type membersControls struct {
	RoleAction   string
	RoleOptions  []string
	RoleSelected string
	RemoveAction string
	Forms        int
}

func membersRowControls(t *testing.T, page *orgstest.Page, username string) membersControls {
	t.Helper()
	row := page.ByTestID("member-" + username)
	if row == nil {
		t.Fatalf("no row for %s on %s", username, page.Path)
	}
	var controls membersControls
	for _, form := range row.FindTag("form") {
		controls.Forms++
		if form.Attr("method") != "post" {
			t.Errorf("%s: form %s does not post", username, form.Attr("action"))
		}
		hasToken := false
		for _, input := range form.FindTag("input") {
			if input.Attr("name") == "csrf_token" && input.Attr("value") != "" {
				hasToken = true
			}
		}
		if !hasToken {
			t.Errorf("%s: form %s has no CSRF token", username, form.Attr("action"))
		}
		action := form.Attr("action")
		switch {
		case strings.HasSuffix(action, "/role/"):
			controls.RoleAction = action
			for _, option := range form.FindTag("option") {
				controls.RoleOptions = append(controls.RoleOptions, option.Attr("value"))
				if _, selected := option.Attrs["selected"]; selected {
					controls.RoleSelected = option.Attr("value")
				}
			}
			if select_ := form.First("select"); select_ == nil || select_.Attr("name") != "role" {
				t.Errorf("%s: role form has no select named role", username)
			}
		case strings.HasSuffix(action, "/remove/"):
			controls.RemoveAction = action
			if button := form.First("button"); button == nil || button.Text() != "Remove" {
				t.Errorf("%s: remove form button is not Remove", username)
			}
		default:
			t.Errorf("%s: unexpected form %s", username, action)
		}
	}
	return controls
}

// membersLeaveForm returns the page's leave form, if it has one.
func membersLeaveForm(t *testing.T, page *orgstest.Page, organization orgs.Organization) (orgstest.Form, bool) {
	t.Helper()
	form, ok := page.Form(membersLeavePath(organization))
	if ok && form.Submit != "Leave" {
		t.Errorf("leave form button = %q, want Leave", form.Submit)
	}
	return form, ok
}

// membersSetJoined rewrites when a member joined, to exercise the date format.
func membersSetJoined(t *testing.T, fixture *membersFixture, organization orgs.Organization, user *orgstest.User, joined time.Time) {
	t.Helper()
	_, err := fixture.env.DB.Bun().ExecContext(context.Background(),
		"UPDATE orgs_memberships SET created_at = ? WHERE organization_id = ? AND user_id = ?",
		joined, organization.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
}

func runMembersContract(t *testing.T, raceRounds int, base ...orgstest.Option) {
	t.Run("S18 any member sees every member ordered by role then username", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("carl", membersOwnerRole),
			membersAs("bert", membersAdminRole), membersAs("adam", membersAdminRole),
			membersAs("mona", membersMemberRole), membersAs("milo", membersMemberRole),
		)
		want := []string{
			"member-carl", "member-olga", "member-adam", "member-bert", "member-milo", "member-mona",
		}
		for _, name := range []string{"olga", "bert", "mona"} {
			page := fixture.env.LoginAs(fixture.user(name)).Get(membersPath(organization))
			if page.Status != http.StatusOK || page.Title() != "Members" || page.H1() != "Members" {
				t.Fatalf("%s: %d title %q h1 %q", name, page.Status, page.Title(), page.H1())
			}
			if got := membersRows(page); strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("%s sees rows %v, want %v", name, got, want)
			}
			if !strings.Contains(page.Header.Get("Cache-Control"), "no-store") {
				t.Errorf("%s: Cache-Control = %q, want no-store", name, page.Header.Get("Cache-Control"))
			}
		}
	})

	t.Run("S18 a row shows username email role and joined date as YYYY-MM-DD in UTC", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole), membersAs("mona", membersMemberRole),
		)
		// 23:30 UTC: a local-time rendering east of Greenwich would show the next day.
		membersSetJoined(t, fixture, organization, fixture.user("olga"), time.Date(2026, 3, 5, 23, 30, 0, 0, time.UTC))
		membersSetJoined(t, fixture, organization, fixture.user("bert"), time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
		membersSetJoined(t, fixture, organization, fixture.user("mona"), time.Date(2027, 1, 1, 0, 0, 1, 0, time.UTC))
		page := fixture.env.LoginAs(fixture.user("mona")).Get(membersPath(organization))
		for name, want := range map[string]struct{ role, joined string }{
			"olga": {"owner", "2026-03-05"}, "bert": {"admin", "2026-12-31"}, "mona": {"member", "2027-01-01"},
		} {
			row := page.ByTestID("member-" + name)
			if row == nil {
				t.Fatalf("no row for %s", name)
			}
			cells := row.FindTag("td")
			if len(cells) < 4 {
				t.Fatalf("%s: row has %d cells", name, len(cells))
			}
			got := []string{
				row.First("th").Text(), cells[0].Text(), cells[1].Text(), cells[2].Text(),
			}
			wantCells := []string{name, name + "@example.com", want.role, want.joined}
			if strings.Join(got, "|") != strings.Join(wantCells, "|") {
				t.Errorf("row %s = %v, want %v", name, got, wantCells)
			}
		}
	})

	t.Run("S18 the list is this organization only and escapes what it shows", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		acme := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("a.b+c@d_e-f", membersMemberRole))
		other := fixture.organization(membersAs("zed", membersOwnerRole), membersAs("olga", membersMemberRole))
		page := fixture.env.LoginAs(fixture.user("olga")).Get(membersPath(acme))
		if got := membersRows(page); strings.Join(got, ",") != "member-olga,member-a.b+c@d_e-f" {
			t.Errorf("rows = %v", got)
		}
		if page.ByTestID("member-zed") != nil {
			t.Error("another organization's member is listed")
		}
		if got := fixture.env.LoginAs(fixture.user("zed")).Get(membersPath(other)); got.Status != http.StatusOK || got.ByTestID("member-zed") == nil {
			t.Errorf("zed in %s = %d", other.Slug, got.Status)
		}
		if strings.Contains(page.Body, "csrf_token\" value=\"\"") {
			t.Error("a form was rendered without its CSRF token")
		}
	})

	t.Run("S18 refusals: anonymous 401, non-member and superuser 404", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole))
		fixture.user("zoe")
		root := fixture.env.NewSuperuser("root")
		if page := fixture.env.Anonymous().Get(membersPath(organization)); page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q", page.Status, page.ErrorCode())
		}
		for _, user := range []*orgstest.User{fixture.user("zoe"), root} {
			if page := fixture.env.LoginAs(user).Get(membersPath(organization)); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("%s = %d %q", user.Username, page.Status, page.ErrorCode())
			}
		}
	})

	t.Run("controls are rendered only where the caller may use them", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("carl", membersOwnerRole),
			membersAs("bert", membersAdminRole), membersAs("adam", membersAdminRole),
			membersAs("mona", membersMemberRole), membersAs("milo", membersMemberRole),
		)
		type want struct{ role, remove bool }
		check := func(viewer string, wants map[string]want, leave bool) {
			t.Helper()
			page := fixture.env.LoginAs(fixture.user(viewer)).Get(membersPath(organization))
			for name, expected := range wants {
				controls := membersRowControls(t, page, name)
				if got := controls.RoleAction != ""; got != expected.role {
					t.Errorf("%s sees role control on %s = %v, want %v", viewer, name, got, expected.role)
				}
				if got := controls.RemoveAction != ""; got != expected.remove {
					t.Errorf("%s sees remove control on %s = %v, want %v", viewer, name, got, expected.remove)
				}
				if expected.role {
					target := fixture.user(name)
					if controls.RoleAction != membersRolePath(organization, target) {
						t.Errorf("%s: role action = %q", name, controls.RoleAction)
					}
					if strings.Join(controls.RoleOptions, ",") != "owner,admin,member" {
						t.Errorf("%s: role options = %v", name, controls.RoleOptions)
					}
					role, _ := fixture.role(organization, target)
					if string(role) != controls.RoleSelected {
						t.Errorf("%s: selected %q, current role %q", name, controls.RoleSelected, role)
					}
				}
				if expected.remove && controls.RemoveAction != membersRemovePath(organization, fixture.user(name)) {
					t.Errorf("%s: remove action = %q", name, controls.RemoveAction)
				}
			}
			if _, got := membersLeaveForm(t, page, organization); got != leave {
				t.Errorf("%s sees leave form = %v, want %v", viewer, got, leave)
			}
		}
		everyone := func(role, remove bool) want { return want{role: role, remove: remove} }
		// An owner (one of two): may change anyone's role, remove anyone but self, and leave.
		check("olga", map[string]want{
			"olga": everyone(true, false), "carl": everyone(true, true),
			"bert": everyone(true, true), "adam": everyone(true, true),
			"mona": everyone(true, true), "milo": everyone(true, true),
		}, true)
		// An admin: no role changes, removes plain members only, may leave.
		check("bert", map[string]want{
			"olga": everyone(false, false), "carl": everyone(false, false),
			"bert": everyone(false, false), "adam": everyone(false, false),
			"mona": everyone(false, true), "milo": everyone(false, true),
		}, true)
		// A member: nothing on any row, may leave.
		check("mona", map[string]want{
			"olga": everyone(false, false), "carl": everyone(false, false),
			"bert": everyone(false, false), "adam": everyone(false, false),
			"mona": everyone(false, false), "milo": everyone(false, false),
		}, true)

		// The only owner of an organization cannot be demoted, removed or leave.
		solo := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole), membersAs("mona", membersMemberRole),
		)
		page := fixture.env.LoginAs(fixture.user("olga")).Get(membersPath(solo))
		if controls := membersRowControls(t, page, "olga"); controls.Forms != 0 {
			t.Errorf("the only owner is offered %+v on their own row", controls)
		}
		for _, name := range []string{"bert", "mona"} {
			if controls := membersRowControls(t, page, name); controls.RoleAction == "" || controls.RemoveAction == "" {
				t.Errorf("the only owner is not offered role and remove on %s: %+v", name, controls)
			}
		}
		if _, ok := membersLeaveForm(t, page, solo); ok {
			t.Error("the only owner is offered Leave")
		}
		// An admin viewing it still leaves.
		if _, ok := membersLeaveForm(t, fixture.env.LoginAs(fixture.user("bert")).Get(membersPath(solo)), solo); !ok {
			t.Error("an admin is not offered Leave")
		}
	})

	t.Run("controls in a personal organization", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		alice := fixture.user("alice")
		personal := fixture.env.PersonalOrganization(alice)
		fixture.env.AddMember(personal, fixture.user("bert"), orgs.RoleAdmin)
		fixture.env.AddMember(personal, fixture.user("carl"), orgs.RoleOwner)

		page := fixture.env.LoginAs(alice).Get(membersPath(personal))
		if controls := membersRowControls(t, page, "alice"); controls.Forms != 0 {
			t.Errorf("the personal owner is offered %+v on their own row", controls)
		}
		if _, ok := membersLeaveForm(t, page, personal); ok {
			t.Error("the personal owner is offered Leave")
		}
		for _, name := range []string{"bert", "carl"} {
			if controls := membersRowControls(t, page, name); controls.RoleAction == "" || controls.RemoveAction == "" {
				t.Errorf("alice is not offered role and remove on %s: %+v", name, controls)
			}
		}

		// Another owner sees no way to touch the personal owner, and may leave.
		page = fixture.env.LoginAs(fixture.user("carl")).Get(membersPath(personal))
		if controls := membersRowControls(t, page, "alice"); controls.Forms != 0 {
			t.Errorf("carl is offered %+v on the personal owner's row", controls)
		}
		if controls := membersRowControls(t, page, "bert"); controls.RoleAction == "" || controls.RemoveAction == "" {
			t.Errorf("carl is not offered role and remove on bert: %+v", controls)
		}
		if _, ok := membersLeaveForm(t, page, personal); !ok {
			t.Error("another owner of a personal organization is not offered Leave")
		}
	})

	t.Run("S19 role change: every actor, target and new role", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		roles := []orgs.Role{orgs.RoleOwner, orgs.RoleAdmin, orgs.RoleMember}
		for _, actorRole := range roles {
			for _, targetRole := range roles {
				for _, newRole := range roles {
					entries := []membersEntry{membersAs("actor", actorRole), membersAs("target", targetRole)}
					if actorRole != orgs.RoleOwner && targetRole != orgs.RoleOwner {
						entries = append(entries, membersAs("keeper", orgs.RoleOwner))
					}
					organization := fixture.organization(entries...)
					name := fmt.Sprintf("%s changes %s to %s", actorRole, targetRole, newRole)
					page := fixture.env.LoginAs(fixture.user("actor")).PostForm(
						membersRolePath(organization, fixture.user("target")), url.Values{"role": {string(newRole)}})
					// Only an owner changes roles (S3b); an owner may set any role
					// on a non-personal member as long as an owner remains, which
					// holds here because the target is never the only owner.
					if actorRole != orgs.RoleOwner {
						if page.Status != http.StatusForbidden || page.ErrorCode() != "permission_denied" {
							t.Errorf("%s = %d %q, want 403 permission_denied", name, page.Status, page.ErrorCode())
						}
						fixture.wantRole(organization, fixture.user("target"), targetRole)
						continue
					}
					if page.Status != http.StatusSeeOther || page.Location() != membersPath(organization) {
						t.Errorf("%s = %d %q, want 303 to the members page", name, page.Status, page.Location())
					}
					fixture.wantRole(organization, fixture.user("target"), newRole)
					fixture.wantRole(organization, fixture.user("actor"), orgs.RoleOwner)
				}
			}
		}
	})

	t.Run("S19 the same role is accepted and changes nothing", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole))
		browser := fixture.env.LoginAs(fixture.user("olga"))
		for _, user := range []string{"olga", "bert"} {
			role, _ := fixture.role(organization, fixture.user(user))
			page := browser.PostForm(membersRolePath(organization, fixture.user(user)), url.Values{"role": {string(role)}})
			if page.Status != http.StatusSeeOther {
				t.Errorf("%s keeps %s = %d", user, role, page.Status)
			}
			fixture.wantRole(organization, fixture.user(user), role)
		}
	})

	t.Run("S19 self demotion needs another owner (S3d)", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		two := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("carl", membersOwnerRole))
		one := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole))
		browser := fixture.env.LoginAs(fixture.user("olga"))

		page := browser.PostForm(membersRolePath(one, fixture.user("olga")), url.Values{"role": {"admin"}})
		if page.Status != http.StatusUnprocessableEntity || page.Title() != "Members" || !strings.Contains(membersAlert(page), membersLastOwnerText) {
			t.Fatalf("last owner demotes self = %d %q alert %q", page.Status, page.Title(), membersAlert(page))
		}
		fixture.wantRole(one, fixture.user("olga"), orgs.RoleOwner)
		// The re-rendered page is the members page, with its rows.
		if got := membersRows(page); len(got) != 2 {
			t.Errorf("422 page rows = %v", got)
		}

		page = browser.PostForm(membersRolePath(two, fixture.user("olga")), url.Values{"role": {"member"}})
		if page.Status != http.StatusSeeOther {
			t.Fatalf("one of two owners demotes self = %d", page.Status)
		}
		fixture.wantRole(two, fixture.user("olga"), orgs.RoleMember)
		if fixture.owners(two) != 1 {
			t.Errorf("owners = %d, want 1", fixture.owners(two))
		}
		// Now carl is the last owner: a demotion of carl by carl is refused.
		page = fixture.env.LoginAs(fixture.user("carl")).PostForm(membersRolePath(two, fixture.user("carl")), url.Values{"role": {"admin"}})
		if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersLastOwnerText) {
			t.Errorf("carl, now the last owner = %d %q", page.Status, membersAlert(page))
		}
	})

	t.Run("S19 and S3e the personal owner's role never changes", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		alice := fixture.user("alice")
		personal := fixture.env.PersonalOrganization(alice)
		fixture.env.AddMember(personal, fixture.user("bert"), orgs.RoleAdmin)
		fixture.env.AddMember(personal, fixture.user("carl"), orgs.RoleOwner)
		for _, actor := range []string{"alice", "carl"} {
			for _, role := range []string{"admin", "member"} {
				page := fixture.env.LoginAs(fixture.user(actor)).PostForm(membersRolePath(personal, alice), url.Values{"role": {role}})
				if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersPersonalRoleText) {
					t.Errorf("%s sets alice to %s = %d %q", actor, role, page.Status, membersAlert(page))
				}
				fixture.wantRole(personal, alice, orgs.RoleOwner)
			}
		}
		// An admin is refused outright, before the personal rule is reached.
		page := fixture.env.LoginAs(fixture.user("bert")).PostForm(membersRolePath(personal, alice), url.Values{"role": {"member"}})
		if page.Status != http.StatusForbidden {
			t.Errorf("admin changes the personal owner = %d", page.Status)
		}
		// Every other rule applies unchanged: alice promotes and demotes the others,
		// and carl, now one of two owners besides alice, demotes himself.
		browser := fixture.env.LoginAs(alice)
		if page := browser.PostForm(membersRolePath(personal, fixture.user("bert")), url.Values{"role": {"owner"}}); page.Status != http.StatusSeeOther {
			t.Errorf("alice promotes bert = %d", page.Status)
		}
		fixture.wantRole(personal, fixture.user("bert"), orgs.RoleOwner)
		if page := fixture.env.LoginAs(fixture.user("carl")).PostForm(membersRolePath(personal, fixture.user("carl")), url.Values{"role": {"member"}}); page.Status != http.StatusSeeOther {
			t.Errorf("carl demotes himself = %d", page.Status)
		}
		// A bare personal organization: the personal owner is also the only owner,
		// and the personal message wins over the last-owner one.
		solo := fixture.env.PersonalOrganization(fixture.user("zoe"))
		page = fixture.env.LoginAs(fixture.user("zoe")).PostForm(membersRolePath(solo, fixture.user("zoe")), url.Values{"role": {"member"}})
		if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersPersonalRoleText) || strings.Contains(membersAlert(page), "at least one owner") {
			t.Errorf("only the personal owner = %d %q", page.Status, membersAlert(page))
		}
	})

	t.Run("S19 refusals: invalid role, unknown or non-member user, anonymous, outsider, csrf, method", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		other := fixture.organization(membersAs("zed", membersOwnerRole), membersAs("stranger", membersMemberRole))
		fixture.user("zoe")
		mona := fixture.user("mona")
		browser := fixture.env.LoginAs(fixture.user("olga"))
		path := membersRolePath(organization, mona)

		for _, role := range []string{"", "superuser", "OWNER", " admin", "admin ", "owner,admin", "all"} {
			page := browser.PostForm(path, url.Values{"role": {role}})
			if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersInvalidRoleText) {
				t.Errorf("role %q = %d %q, want 422 %q", role, page.Status, membersAlert(page), membersInvalidRoleText)
			}
			fixture.wantRole(organization, mona, orgs.RoleMember)
		}
		if page := browser.PostForm(path, url.Values{}); page.Status != http.StatusUnprocessableEntity {
			t.Errorf("no role field = %d", page.Status)
		}

		for name, target := range map[string]string{
			"unknown uuid":        membersPath(organization) + uuid.NewString() + "/role/",
			"not a uuid":          membersPath(organization) + "mona/role/",
			"injection":           membersPath(organization) + url.PathEscape("x' OR '1'='1") + "/role/",
			"user of another":     membersPath(organization) + fixture.user("stranger").ID + "/role/",
			"existing non-member": membersPath(organization) + fixture.user("zoe").ID + "/role/",
		} {
			page := browser.PostForm(target, url.Values{"role": {"admin"}})
			if page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("%s = %d %q, want 404 not_found", name, page.Status, page.ErrorCode())
			}
		}
		// An unknown user wins over an invalid role.
		if page := browser.PostForm(membersPath(organization)+uuid.NewString()+"/role/", url.Values{"role": {"bogus"}}); page.Status != http.StatusNotFound {
			t.Errorf("unknown user, invalid role = %d, want 404", page.Status)
		}
		fixture.wantRole(other, fixture.user("stranger"), orgs.RoleMember)

		// The upper-case spelling of a real id is the same user.
		if page := browser.PostForm(membersPath(organization)+strings.ToUpper(mona.ID)+"/role/", url.Values{"role": {"admin"}}); page.Status != http.StatusSeeOther {
			t.Errorf("upper-case id = %d", page.Status)
		}
		fixture.wantRole(organization, mona, orgs.RoleAdmin)

		if page := fixture.env.Anonymous().PostForm(path, url.Values{"role": {"owner"}}); page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q", page.Status, page.ErrorCode())
		}
		root := fixture.env.NewSuperuser("root")
		for _, outsider := range []*orgstest.User{fixture.user("zoe"), root, fixture.user("stranger")} {
			page := fixture.env.LoginAs(outsider).PostForm(path, url.Values{"role": {"owner"}})
			if page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("%s = %d %q, want 404", outsider.Username, page.Status, page.ErrorCode())
			}
		}
		if page := browser.PostFormWithoutToken(path, url.Values{"role": {"owner"}}); page.Status != http.StatusForbidden || page.ErrorCode() != "csrf_failed" {
			t.Errorf("no CSRF token = %d %q", page.Status, page.ErrorCode())
		}
		if page := browser.Get(path); page.Status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want 405", path, page.Status)
		}
		fixture.wantRole(organization, mona, orgs.RoleAdmin)
		fixture.wantRole(organization, fixture.user("olga"), orgs.RoleOwner)
	})

	t.Run("S19 superuser and staff status grant nothing", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		root := fixture.env.NewSuperuser("root")
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		fixture.env.AddMember(organization, root, orgs.RoleAdmin)
		browser := fixture.env.LoginAs(root)
		if page := browser.PostForm(membersRolePath(organization, fixture.user("mona")), url.Values{"role": {"admin"}}); page.Status != http.StatusForbidden {
			t.Errorf("superuser admin changes a role = %d, want 403", page.Status)
		}
		if page := browser.PostForm(membersRemovePath(organization, fixture.user("olga")), url.Values{}); page.Status != http.StatusForbidden {
			t.Errorf("superuser admin removes an owner = %d, want 403", page.Status)
		}
		fixture.wantRole(organization, fixture.user("olga"), orgs.RoleOwner)
		fixture.wantRole(organization, fixture.user("mona"), orgs.RoleMember)
	})

	t.Run("S19 and S5b a change reaches the very next request", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole))
		olga := fixture.env.LoginAs(fixture.user("olga"))
		bert := fixture.env.LoginAs(fixture.user("bert"))
		invitations := "/o/" + organization.Slug + "/invitations/"
		if page := bert.Get(invitations); page.Status != http.StatusOK {
			t.Fatalf("admin invitations = %d", page.Status)
		}
		if page := olga.PostForm(membersRolePath(organization, fixture.user("bert")), url.Values{"role": {"member"}}); page.Status != http.StatusSeeOther {
			t.Fatalf("demote = %d", page.Status)
		}
		if page := bert.Get(invitations); page.Status != http.StatusForbidden {
			t.Errorf("demoted admin invitations = %d, want 403", page.Status)
		}
		if page := bert.PostForm(membersRolePath(organization, fixture.user("bert")), url.Values{"role": {"owner"}}); page.Status != http.StatusForbidden {
			t.Errorf("demoted member promotes self = %d, want 403", page.Status)
		}
		if page := olga.PostForm(membersRolePath(organization, fixture.user("bert")), url.Values{"role": {"owner"}}); page.Status != http.StatusSeeOther {
			t.Fatalf("promote = %d", page.Status)
		}
		// The new owner may change roles on the next request.
		if page := bert.PostForm(membersRolePath(organization, fixture.user("olga")), url.Values{"role": {"admin"}}); page.Status != http.StatusSeeOther {
			t.Errorf("new owner demotes the old = %d, want 303", page.Status)
		}
		fixture.wantRole(organization, fixture.user("olga"), orgs.RoleAdmin)
		if page := olga.PostForm(membersRolePath(organization, fixture.user("bert")), url.Values{"role": {"member"}}); page.Status != http.StatusForbidden {
			t.Errorf("old owner after demotion = %d, want 403", page.Status)
		}
	})

	t.Run("S20 remove: every actor and target", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		roles := []orgs.Role{orgs.RoleOwner, orgs.RoleAdmin, orgs.RoleMember}
		for _, actorRole := range roles {
			for _, targetRole := range roles {
				entries := []membersEntry{membersAs("actor", actorRole), membersAs("target", targetRole)}
				if actorRole != orgs.RoleOwner && targetRole != orgs.RoleOwner {
					entries = append(entries, membersAs("keeper", orgs.RoleOwner))
				}
				organization := fixture.organization(entries...)
				name := fmt.Sprintf("%s removes %s", actorRole, targetRole)
				page := fixture.env.LoginAs(fixture.user("actor")).PostForm(
					membersRemovePath(organization, fixture.user("target")), url.Values{})
				allowed := actorRole == orgs.RoleOwner || (actorRole == orgs.RoleAdmin && targetRole == orgs.RoleMember)
				if !allowed {
					if page.Status != http.StatusForbidden || page.ErrorCode() != "permission_denied" {
						t.Errorf("%s = %d %q, want 403 permission_denied", name, page.Status, page.ErrorCode())
					}
					fixture.wantRole(organization, fixture.user("target"), targetRole)
					continue
				}
				if page.Status != http.StatusSeeOther || page.Location() != membersPath(organization) {
					t.Errorf("%s = %d %q, want 303 to the members page", name, page.Status, page.Location())
				}
				fixture.wantGone(organization, fixture.user("target"))
				fixture.wantRole(organization, fixture.user("actor"), actorRole)
			}
		}
	})

	t.Run("S20 removing oneself is refused whatever the role", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("carl", membersOwnerRole),
			membersAs("bert", membersAdminRole), membersAs("mona", membersMemberRole),
		)
		for _, name := range []string{"olga", "bert", "mona"} {
			user := fixture.user(name)
			for _, id := range []string{user.ID, strings.ToUpper(user.ID)} {
				page := fixture.env.LoginAs(user).PostForm(membersPath(organization)+id+"/remove/", url.Values{})
				if page.Status != http.StatusForbidden || page.ErrorCode() != "permission_denied" {
					t.Errorf("%s removes self (%s) = %d %q", name, id, page.Status, page.ErrorCode())
				}
			}
			if _, ok := fixture.role(organization, user); !ok {
				t.Errorf("%s was removed", name)
			}
		}
	})

	t.Run("S20 and S3e the personal owner is never removed", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		alice := fixture.user("alice")
		personal := fixture.env.PersonalOrganization(alice)
		fixture.env.AddMember(personal, fixture.user("bert"), orgs.RoleAdmin)
		fixture.env.AddMember(personal, fixture.user("carl"), orgs.RoleOwner)
		fixture.env.AddMember(personal, fixture.user("mona"), orgs.RoleMember)

		page := fixture.env.LoginAs(fixture.user("carl")).PostForm(membersRemovePath(personal, alice), url.Values{})
		if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersPersonalRemoveTxt) {
			t.Errorf("owner removes the personal owner = %d %q", page.Status, membersAlert(page))
		}
		if page := fixture.env.LoginAs(fixture.user("bert")).PostForm(membersRemovePath(personal, alice), url.Values{}); page.Status != http.StatusForbidden {
			t.Errorf("admin removes the personal owner = %d, want 403", page.Status)
		}
		fixture.wantRole(personal, alice, orgs.RoleOwner)
		// Every other rule applies unchanged: alice removes a member, the admin removes a member.
		if page := fixture.env.LoginAs(alice).PostForm(membersRemovePath(personal, fixture.user("bert")), url.Values{}); page.Status != http.StatusSeeOther {
			t.Errorf("alice removes bert = %d", page.Status)
		}
		fixture.wantGone(personal, fixture.user("bert"))
		if page := fixture.env.LoginAs(alice).PostForm(membersRemovePath(personal, fixture.user("carl")), url.Values{}); page.Status != http.StatusSeeOther {
			t.Errorf("alice removes carl = %d", page.Status)
		}
	})

	t.Run("S20 refusals: unknown or non-member user, anonymous, outsider, csrf, method", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		fixture.organization(membersAs("zed", membersOwnerRole), membersAs("stranger", membersMemberRole))
		fixture.user("zoe")
		browser := fixture.env.LoginAs(fixture.user("olga"))
		for name, target := range map[string]string{
			"unknown uuid":        membersPath(organization) + uuid.NewString() + "/remove/",
			"not a uuid":          membersPath(organization) + "mona/remove/",
			"user of another":     membersPath(organization) + fixture.user("stranger").ID + "/remove/",
			"existing non-member": membersPath(organization) + fixture.user("zoe").ID + "/remove/",
		} {
			if page := browser.PostForm(target, url.Values{}); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("%s = %d %q, want 404 not_found", name, page.Status, page.ErrorCode())
			}
		}
		// An admin gets 404, not 403, for somebody who is not a member: the
		// permission passes and the user is simply not there.
		fixture.env.AddMember(organization, fixture.user("bert"), orgs.RoleAdmin)
		if page := fixture.env.LoginAs(fixture.user("bert")).PostForm(membersPath(organization)+uuid.NewString()+"/remove/", url.Values{}); page.Status != http.StatusNotFound {
			t.Errorf("admin removes an unknown user = %d", page.Status)
		}
		mona := fixture.user("mona")
		path := membersRemovePath(organization, mona)
		if page := fixture.env.Anonymous().PostForm(path, url.Values{}); page.Status != http.StatusUnauthorized {
			t.Errorf("anonymous = %d", page.Status)
		}
		root := fixture.env.NewSuperuser("root")
		for _, outsider := range []*orgstest.User{fixture.user("zoe"), root} {
			if page := fixture.env.LoginAs(outsider).PostForm(path, url.Values{}); page.Status != http.StatusNotFound {
				t.Errorf("%s = %d, want 404", outsider.Username, page.Status)
			}
		}
		if page := browser.PostFormWithoutToken(path, url.Values{}); page.Status != http.StatusForbidden || page.ErrorCode() != "csrf_failed" {
			t.Errorf("no CSRF token = %d %q", page.Status, page.ErrorCode())
		}
		if page := browser.Get(path); page.Status != http.StatusMethodNotAllowed {
			t.Errorf("GET = %d, want 405", page.Status)
		}
		fixture.wantRole(organization, mona, orgs.RoleMember)
	})

	t.Run("S20 and S5b a removed member's very next request is 404", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole), membersAs("mona", membersMemberRole))
		bert := fixture.env.LoginAs(fixture.user("bert"))
		mona := fixture.env.LoginAs(fixture.user("mona"))
		if page := mona.Get(membersPath(organization)); page.Status != http.StatusOK {
			t.Fatalf("member = %d", page.Status)
		}
		if page := bert.PostForm(membersRemovePath(organization, fixture.user("mona")), url.Values{}); page.Status != http.StatusSeeOther {
			t.Fatalf("remove = %d", page.Status)
		}
		for _, path := range []string{"/o/" + organization.Slug + "/", membersPath(organization)} {
			if page := mona.Get(path); page.Status != http.StatusNotFound || page.ErrorCode() != "not_found" {
				t.Errorf("removed member GET %s = %d %q", path, page.Status, page.ErrorCode())
			}
		}
		if page := mona.PostForm(membersLeavePath(organization), url.Values{}); page.Status != http.StatusNotFound {
			t.Errorf("removed member leaves = %d, want 404", page.Status)
		}
		// The removed user still has their other organizations.
		if page := mona.Get("/o/" + fixture.env.PersonalOrganization(fixture.user("mona")).Slug + "/"); page.Status != http.StatusOK {
			t.Errorf("removed member's personal organization = %d", page.Status)
		}
		// And the page no longer lists them.
		if page := bert.Get(membersPath(organization)); page.ByTestID("member-mona") != nil {
			t.Error("a removed member is still listed")
		}
	})

	t.Run("S21 leave: members of every role, the last owner and the personal owner", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		// Owner of two, admin, member: each leaves and lands on /orgs/.
		for _, role := range []orgs.Role{orgs.RoleOwner, orgs.RoleAdmin, orgs.RoleMember} {
			entries := []membersEntry{membersAs("leaver", role), membersAs("stayer", orgs.RoleOwner)}
			organization := fixture.organization(entries...)
			page := fixture.env.LoginAs(fixture.user("leaver")).PostForm(membersLeavePath(organization), url.Values{})
			if page.Status != http.StatusSeeOther || page.Location() != "/orgs/" {
				t.Errorf("%s leaves = %d %q, want 303 /orgs/", role, page.Status, page.Location())
			}
			fixture.wantGone(organization, fixture.user("leaver"))
			fixture.wantRole(organization, fixture.user("stayer"), orgs.RoleOwner)
		}

		// The last owner cannot leave, whoever else is there.
		solo := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole))
		page := fixture.env.LoginAs(fixture.user("olga")).PostForm(membersLeavePath(solo), url.Values{})
		if page.Status != http.StatusUnprocessableEntity || page.Title() != "Members" || !strings.Contains(membersAlert(page), membersLastOwnerText) {
			t.Errorf("last owner leaves = %d %q %q", page.Status, page.Title(), membersAlert(page))
		}
		fixture.wantRole(solo, fixture.user("olga"), orgs.RoleOwner)
		alone := fixture.organization(membersAs("loner", membersOwnerRole))
		if page := fixture.env.LoginAs(fixture.user("loner")).PostForm(membersLeavePath(alone), url.Values{}); page.Status != http.StatusUnprocessableEntity {
			t.Errorf("sole member leaves = %d", page.Status)
		}

		// The personal owner cannot leave, even when another owner exists.
		alice := fixture.user("alice")
		personal := fixture.env.PersonalOrganization(alice)
		fixture.env.AddMember(personal, fixture.user("carl"), orgs.RoleOwner)
		fixture.env.AddMember(personal, fixture.user("mona"), orgs.RoleMember)
		page = fixture.env.LoginAs(alice).PostForm(membersLeavePath(personal), url.Values{})
		if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersPersonalLeaveText) {
			t.Errorf("personal owner leaves = %d %q", page.Status, membersAlert(page))
		}
		fixture.wantRole(personal, alice, orgs.RoleOwner)
		// Everyone else may leave a personal organization (S3e changes nothing else).
		for _, name := range []string{"carl", "mona"} {
			if page := fixture.env.LoginAs(fixture.user(name)).PostForm(membersLeavePath(personal), url.Values{}); page.Status != http.StatusSeeOther {
				t.Errorf("%s leaves a personal organization = %d", name, page.Status)
			}
			fixture.wantGone(personal, fixture.user(name))
		}
	})

	t.Run("S21 leave refusals: anonymous 401, outsider 404, csrf, method", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		fixture.user("zoe")
		path := membersLeavePath(organization)
		if page := fixture.env.Anonymous().PostForm(path, url.Values{}); page.Status != http.StatusUnauthorized || page.ErrorCode() != "authentication_required" {
			t.Errorf("anonymous = %d %q", page.Status, page.ErrorCode())
		}
		root := fixture.env.NewSuperuser("root")
		for _, outsider := range []*orgstest.User{fixture.user("zoe"), root} {
			if page := fixture.env.LoginAs(outsider).PostForm(path, url.Values{}); page.Status != http.StatusNotFound {
				t.Errorf("%s = %d, want 404", outsider.Username, page.Status)
			}
		}
		mona := fixture.env.LoginAs(fixture.user("mona"))
		if page := mona.PostFormWithoutToken(path, url.Values{}); page.Status != http.StatusForbidden || page.ErrorCode() != "csrf_failed" {
			t.Errorf("no CSRF token = %d %q", page.Status, page.ErrorCode())
		}
		if page := mona.Get(path); page.Status != http.StatusMethodNotAllowed {
			t.Errorf("GET = %d, want 405", page.Status)
		}
		fixture.wantRole(organization, fixture.user("mona"), orgs.RoleMember)
	})

	t.Run("S21 leaving clears the last-used organization", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))
		mona := fixture.env.LoginAs(fixture.user("mona"))
		if page := mona.Get("/o/" + organization.Slug + "/"); page.Status != http.StatusOK {
			t.Fatalf("home = %d", page.Status)
		}
		if page := mona.Get("/__members/last"); page.Body != "true|"+organization.ID {
			t.Fatalf("last-used before leaving = %q, want %q", page.Body, "true|"+organization.ID)
		}
		page := mona.Submit(membersMustForm(t, mona.Get(membersPath(organization)), membersLeavePath(organization)), nil)
		if page.Status != http.StatusSeeOther || page.Location() != "/orgs/" {
			t.Fatalf("leave through the page's own form = %d %q", page.Status, page.Location())
		}
		if page := mona.Get("/__members/last"); page.Body != "false|" {
			t.Errorf("last-used after leaving = %q, want it cleared", page.Body)
		}
		// GET / now lands on the personal organization.
		personal := fixture.env.PersonalOrganization(fixture.user("mona"))
		if page := mona.Get("/"); page.Location() != "/o/"+personal.Slug+"/" {
			t.Errorf("GET / = %d %q, want the personal organization", page.Status, page.Location())
		}
	})

	t.Run("a role change and a removal through the page's own forms", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole), membersAs("mona", membersMemberRole))
		olga := fixture.env.LoginAs(fixture.user("olga"))
		page := olga.Get(membersPath(organization))
		form := membersMustForm(t, page, membersRolePath(organization, fixture.user("mona")))
		if form.Submit != "Change role" {
			t.Errorf("role form button = %q", form.Submit)
		}
		if got := olga.Submit(form, url.Values{"role": {"admin"}}); got.Status != http.StatusSeeOther || got.Location() != membersPath(organization) {
			t.Fatalf("role through the form = %d %q", got.Status, got.Location())
		}
		fixture.wantRole(organization, fixture.user("mona"), orgs.RoleAdmin)
		page = olga.Get(membersPath(organization))
		removal := membersMustForm(t, page, membersRemovePath(organization, fixture.user("mona")))
		if got := olga.Submit(removal, nil); got.Status != http.StatusSeeOther {
			t.Fatalf("removal through the form = %d", got.Status)
		}
		fixture.wantGone(organization, fixture.user("mona"))
	})

	t.Run("a successful change answers HTMX with HX-Redirect and 204", func(t *testing.T) {
		fixture := newMembersFixture(t, base...)
		organization := fixture.organization(
			membersAs("olga", membersOwnerRole), membersAs("bert", membersAdminRole),
			membersAs("mona", membersMemberRole), membersAs("milo", membersMemberRole),
		)
		browser := fixture.env.LoginAs(fixture.user("olga"))
		for name, call := range map[string]struct {
			path     string
			values   url.Values
			redirect string
		}{
			"role":   {membersRolePath(organization, fixture.user("mona")), url.Values{"role": {"admin"}}, membersPath(organization)},
			"remove": {membersRemovePath(organization, fixture.user("milo")), url.Values{}, membersPath(organization)},
		} {
			page := browser.PostFormHTMX(call.path, call.values)
			if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != call.redirect {
				t.Errorf("%s = %d HX-Redirect %q, want 204 %q", name, page.Status, page.Header.Get("HX-Redirect"), call.redirect)
			}
		}
		fixture.wantRole(organization, fixture.user("mona"), orgs.RoleAdmin)
		fixture.wantGone(organization, fixture.user("milo"))
		page := fixture.env.LoginAs(fixture.user("bert")).PostFormHTMX(membersLeavePath(organization), url.Values{})
		if page.Status != http.StatusNoContent || page.Header.Get("HX-Redirect") != "/orgs/" {
			t.Errorf("leave = %d HX-Redirect %q", page.Status, page.Header.Get("HX-Redirect"))
		}
		// A refusal over HTMX is still 422 with the message, not a redirect.
		page = browser.PostFormHTMX(membersRolePath(organization, fixture.user("mona")), url.Values{"role": {"nope"}})
		if page.Status != http.StatusUnprocessableEntity || !strings.Contains(membersAlert(page), membersInvalidRoleText) {
			t.Errorf("HTMX refusal = %d %q", page.Status, membersAlert(page))
		}
	})

	t.Run("S3d concurrent changes never leave an organization without an owner", func(t *testing.T) {
		membersRaceContract(t, raceRounds, base...)
	})
}

func membersMustForm(t *testing.T, page *orgstest.Page, action string) orgstest.Form {
	t.Helper()
	form, ok := page.Form(action)
	if !ok {
		t.Fatalf("%s has no form posting to %s", page.Path, action)
	}
	return form
}

// membersRaceCall is one request of a concurrent pair.
type membersRaceCall struct {
	client *orgstest.Client
	path   string
	values url.Values
}

// membersRace sends every call at once, each with its CSRF token fetched
// beforehand, and returns the pages in call order.
func membersRace(calls ...membersRaceCall) []*orgstest.Page {
	for _, call := range calls {
		call.values.Set("csrf_token", call.client.CSRFToken())
	}
	pages := make([]*orgstest.Page, len(calls))
	start := make(chan struct{})
	var group sync.WaitGroup
	for index, call := range calls {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			pages[index] = call.client.PostForm(call.path, call.values)
		}()
	}
	close(start)
	group.Wait()
	return pages
}

func membersStatuses(pages []*orgstest.Page) string {
	statuses := make([]int, len(pages))
	for index, page := range pages {
		statuses[index] = page.Status
	}
	sort.Ints(statuses)
	return fmt.Sprint(statuses)
}

// membersRaceContract runs the pairs and triples of conflicting changes that
// would leave zero owners without the organization row lock, many rounds each,
// on a fresh organization every round. Whatever order the requests are
// served in, an owner remains and exactly the right number of changes win.
func membersRaceContract(t *testing.T, rounds int, base ...orgstest.Option) {
	fixture := newMembersFixture(t, base...)
	type scenario struct {
		name     string
		owners   []string
		calls    func(organization orgs.Organization, clients map[string]*orgstest.Client) []membersRaceCall
		statuses string
	}
	role := func(client *orgstest.Client, organization orgs.Organization, target, value string, fixture *membersFixture) membersRaceCall {
		return membersRaceCall{client, membersRolePath(organization, fixture.user(target)), url.Values{"role": {value}}}
	}
	scenarios := []scenario{
		{
			name: "each of two owners demotes the other", owners: []string{"olga", "carl"},
			// The loser's demotion finds its actor already demoted: 403.
			statuses: "[303 403]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{role(c["olga"], o, "carl", "admin", fixture), role(c["carl"], o, "olga", "admin", fixture)}
			},
		},
		{
			name: "each of two owners demotes themselves", owners: []string{"olga", "carl"},
			statuses: "[303 422]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{role(c["olga"], o, "olga", "member", fixture), role(c["carl"], o, "carl", "member", fixture)}
			},
		},
		{
			name: "both of two owners leave", owners: []string{"olga", "carl"},
			statuses: "[303 422]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					{c["olga"], membersLeavePath(o), url.Values{}},
					{c["carl"], membersLeavePath(o), url.Values{}},
				}
			},
		},
		{
			name: "one owner demotes themselves while the other leaves", owners: []string{"olga", "carl"},
			statuses: "[303 422]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					role(c["olga"], o, "olga", "admin", fixture),
					{c["carl"], membersLeavePath(o), url.Values{}},
				}
			},
		},
		{
			name: "each of two owners removes the other", owners: []string{"olga", "carl"},
			// The loser's actor is gone by the time it runs: 404.
			statuses: "[303 404]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					{c["olga"], membersRemovePath(o, fixture.user("carl")), url.Values{}},
					{c["carl"], membersRemovePath(o, fixture.user("olga")), url.Values{}},
				}
			},
		},
		{
			name: "one owner removes the other while the other demotes them", owners: []string{"olga", "carl"},
			// Whichever runs second finds its actor removed (404) or demoted (403).
			statuses: "",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					{c["olga"], membersRemovePath(o, fixture.user("carl")), url.Values{}},
					role(c["carl"], o, "olga", "member", fixture),
				}
			},
		},
		{
			name: "three owners all demote themselves", owners: []string{"olga", "carl", "otto"},
			statuses: "[303 303 422]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					role(c["olga"], o, "olga", "member", fixture),
					role(c["carl"], o, "carl", "member", fixture),
					role(c["otto"], o, "otto", "member", fixture),
				}
			},
		},
		{
			name: "three owners all leave", owners: []string{"olga", "carl", "otto"},
			statuses: "[303 303 422]",
			calls: func(o orgs.Organization, c map[string]*orgstest.Client) []membersRaceCall {
				return []membersRaceCall{
					{c["olga"], membersLeavePath(o), url.Values{}},
					{c["carl"], membersLeavePath(o), url.Values{}},
					{c["otto"], membersLeavePath(o), url.Values{}},
				}
			},
		},
	}
	for _, current := range scenarios {
		t.Run(current.name, func(t *testing.T) {
			for round := 0; round < rounds; round++ {
				entries := make([]membersEntry, 0, len(current.owners))
				clients := map[string]*orgstest.Client{}
				for _, name := range current.owners {
					entries = append(entries, membersAs(name, orgs.RoleOwner))
					clients[name] = fixture.env.LoginAs(fixture.user(name))
				}
				organization := fixture.organization(entries...)
				pages := membersRace(current.calls(organization, clients)...)
				if current.statuses != "" && membersStatuses(pages) != current.statuses {
					t.Fatalf("round %d: statuses %s, want %s (%v)", round, membersStatuses(pages), current.statuses, membersBodies(pages))
				}
				if owners := fixture.owners(organization); owners < 1 {
					t.Fatalf("round %d: the organization has %d owners after %s", round, owners, membersStatuses(pages))
				}
				for index, page := range pages {
					switch page.Status {
					case http.StatusSeeOther, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
					default:
						t.Fatalf("round %d: call %d answered %d: %s", round, index, page.Status, page.Body)
					}
				}
			}
		})
	}
}

func membersBodies(pages []*orgstest.Page) []string {
	bodies := make([]string, len(pages))
	for index, page := range pages {
		bodies[index] = fmt.Sprintf("%d %s", page.Status, membersAlert(page))
	}
	return bodies
}
