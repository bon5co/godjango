package orgs_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// S26a: an invitation is usable only while its inviter could still issue it.
// The same answer shows on the three places an invitation is read: the pending
// list (S22), the accept page (S25) and the accept POST (S26). Runs on SQLite
// here and on PostgreSQL in the integration-tagged file.

func TestInvitationInviterValidityOnSQLite(t *testing.T) { runInvitationInviterContract(t) }

// issuableSurfaces reads the pending list, the signed-in accept page and the
// anonymous join page for the invitation, without consuming it.
type issuableSurfaces struct {
	listed, signedIn, anonymous bool
}

func readIssuable(t *testing.T, fixture *invitationsFixture, token, email string, invitee *orgstest.Client) issuableSurfaces {
	t.Helper()
	read := func(page *orgstest.Page) bool {
		t.Helper()
		switch page.Status {
		case http.StatusOK:
			return true
		case http.StatusNotFound:
			if !strings.Contains(page.Text(), invitationsGoneText) {
				t.Fatalf("%s = 404 without %q: %s", page.Path, invitationsGoneText, page.Text())
			}
			return false
		default:
			t.Fatalf("%s = %d, want 200 or 404", page.Path, page.Status)
			return false
		}
	}
	list := fixture.env.LoginAs(fixture.owner).Get(invitationsPath)
	if list.Status != http.StatusOK {
		t.Fatalf("invitations list = %d", list.Status)
	}
	path := "/invitations/" + token + "/"
	return issuableSurfaces{
		listed:    strings.Contains(list.Text(), email),
		signedIn:  read(invitee.Get(path)),
		anonymous: read(fixture.env.Anonymous().Get(path)),
	}
}

// expectIssuable asserts all three surfaces agree on want, then posts the
// accept and asserts its outcome, which consumes the invitation. A usable
// invitation makes invitee a member with wantRole; an unusable one leaves the
// invitation row unaccepted and invitee outside the organization.
func expectIssuable(t *testing.T, fixture *invitationsFixture, token, email string, invitee *orgstest.User, want bool, wantRole orgs.Role) {
	t.Helper()
	client := fixture.env.LoginAs(invitee)
	got := readIssuable(t, fixture, token, email, client)
	if got != (issuableSurfaces{listed: want, signedIn: want, anonymous: want}) {
		t.Errorf("surfaces for %s: listed %v, accept page %v, join page %v; want all %v", email, got.listed, got.signedIn, got.anonymous, want)
	}
	page := client.PostForm("/invitations/"+token+"/", url.Values{})
	member, err := fixture.env.Store.Membership(context.Background(), fixture.acme.ID, invitee.ID)
	row := fixture.rowByHash(t, token)
	if want {
		if page.Status != http.StatusSeeOther || page.Location() != "/o/acme/" {
			t.Errorf("accept = %d %q, want 303 /o/acme/", page.Status, page.Location())
		}
		if err != nil || member.Role != wantRole {
			t.Errorf("membership = %+v, %v; want role %s", member, err, wantRole)
		}
		if row.AcceptedAt == nil {
			t.Error("accepted invitation has no accepted_at")
		}
		return
	}
	if page.Status != http.StatusNotFound || !strings.Contains(page.Text(), invitationsGoneText) {
		t.Errorf("accept = %d %q, want 404 %q", page.Status, page.Text(), invitationsGoneText)
	}
	if err == nil {
		t.Errorf("an unusable invitation made %s a %s", invitee.Username, member.Role)
	}
	if row.AcceptedAt != nil || row.AcceptedByID != nil {
		t.Errorf("an unusable invitation was claimed: %+v", row)
	}
}

func inviterContractExpect(t *testing.T, page *orgstest.Page, status int, what string) {
	t.Helper()
	if page.Status != status {
		t.Fatalf("%s = %d, want %d: %s", what, page.Status, status, page.Text())
	}
}

func runInvitationInviterContract(t *testing.T, base ...orgstest.Option) {
	remove := func(f *invitationsFixture, actor, target *orgstest.User) {
		t.Helper()
		inviterContractExpect(t, f.env.LoginAs(actor).PostForm("/o/acme/members/"+target.ID+"/remove/", url.Values{}), http.StatusSeeOther, "remove "+target.Username)
	}
	setRole := func(f *invitationsFixture, actor, target *orgstest.User, role orgs.Role) {
		t.Helper()
		inviterContractExpect(t, f.env.LoginAs(actor).PostForm("/o/acme/members/"+target.ID+"/role/", url.Values{"role": {string(role)}}), http.StatusSeeOther, "role of "+target.Username)
	}
	// inviteAs makes the invitation as the user through the invitation form.
	inviteAs := func(f *invitationsFixture, who *orgstest.User, email string, role orgs.Role) string {
		t.Helper()
		page := f.invite(f.env.LoginAs(who), email, string(role))
		return invitationsTokenOf(t, invitationsLink(t, page))
	}

	t.Run("an invitation whose inviter is still an admin is usable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleAdmin)
	})

	t.Run("a member invitation of an admin is usable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleMember)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleMember)
	})

	t.Run("an owner invitation of an owner who is still an owner is usable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.owner, "ana@example.com", orgs.RoleOwner)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleOwner)
	})

	t.Run("the inviter is removed", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		remove(f, f.owner, f.admin)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("the inviter leaves", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		inviterContractExpect(t, f.env.LoginAs(f.admin).PostForm("/o/acme/leave/", url.Values{}), http.StatusSeeOther, "leave")
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("the inviter is demoted to member", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleMember)
		setRole(f, f.owner, f.admin, orgs.RoleMember)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("an owner demoted to admin no longer issues an owner invitation", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		omar := f.env.NewUser("omar")
		f.env.AddMember(f.acme, omar, orgs.RoleOwner)
		token := inviteAs(f, omar, "ana@example.com", orgs.RoleOwner)
		setRole(f, f.owner, omar, orgs.RoleAdmin)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("an owner demoted to admin still issues an admin invitation", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		omar := f.env.NewUser("omar")
		f.env.AddMember(f.acme, omar, orgs.RoleOwner)
		token := inviteAs(f, omar, "ana@example.com", orgs.RoleAdmin)
		setRole(f, f.owner, omar, orgs.RoleAdmin)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleAdmin)
	})

	t.Run("an owner demoted to member no longer issues an admin invitation", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		omar := f.env.NewUser("omar")
		f.env.AddMember(f.acme, omar, orgs.RoleOwner)
		token := inviteAs(f, omar, "ana@example.com", orgs.RoleAdmin)
		setRole(f, f.owner, omar, orgs.RoleMember)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("an admin promoted to owner keeps the invitations they made", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		setRole(f, f.owner, f.admin, orgs.RoleOwner)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleAdmin)
	})

	t.Run("the inviter's user is deleted at the database level", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		if _, err := f.env.DB.Bun().NewRaw("DELETE FROM auth_users WHERE id = ?", f.admin.ID).Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
		if row := f.rowByHash(t, token); row.InvitedByID != nil {
			t.Fatalf("invited_by_id = %v after the inviter's user was deleted, want NULL", *row.InvitedByID)
		}
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("an invitation with no inviter is unusable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		_, token, err := f.env.Store.CreateInvitation(context.Background(), orgs.NewInvitation{
			OrganizationID: f.acme.ID, Email: "ana@example.com", Role: orgs.RoleMember, Now: f.clock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("an owner invitation recorded for an admin was never issuable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		_, token, err := f.env.Store.CreateInvitation(context.Background(), orgs.NewInvitation{
			OrganizationID: f.acme.ID, Email: "ana@example.com", Role: orgs.RoleOwner, InvitedByID: f.admin.ID, Now: f.clock.Now(),
		})
		if err != nil {
			t.Fatal(err)
		}
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("validity follows the inviter: removed then added back as admin", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		remove(f, f.owner, f.admin)
		client := f.env.LoginAs(f.outsider)
		if got := readIssuable(t, f, token, "ana@example.com", client); got != (issuableSurfaces{}) {
			t.Fatalf("while the inviter is out: %+v, want all false", got)
		}
		f.env.AddMember(f.acme, f.admin, orgs.RoleAdmin)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, true, orgs.RoleAdmin)
	})

	t.Run("validity follows the inviter: added back only as member stays unusable", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		token := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		remove(f, f.owner, f.admin)
		f.env.AddMember(f.acme, f.admin, orgs.RoleMember)
		expectIssuable(t, f, token, "ana@example.com", f.outsider, false, "")
	})

	t.Run("a new invitation for the same email still revokes the old one of a removed inviter", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		old := inviteAs(f, f.admin, "ana@example.com", orgs.RoleAdmin)
		remove(f, f.owner, f.admin)
		fresh := inviteAs(f, f.owner, "ana@example.com", orgs.RoleMember)
		if row := f.rowByHash(t, old); row.RevokedAt == nil {
			t.Fatal("the new invitation did not revoke the old pending one of the removed inviter")
		}
		// Adding the inviter back must not bring the superseded link back.
		f.env.AddMember(f.acme, f.admin, orgs.RoleAdmin)
		client := f.env.LoginAs(f.outsider)
		if page := client.Get("/invitations/" + old + "/"); page.Status != http.StatusNotFound {
			t.Errorf("superseded invitation after its inviter came back = %d, want 404", page.Status)
		}
		expectIssuable(t, f, fresh, "ana@example.com", f.outsider, true, orgs.RoleMember)
	})

	t.Run("only the invitations whose inviter is gone leave the pending list", func(t *testing.T) {
		f := invitationsSetup(t, base, false)
		keep := inviteAs(f, f.owner, "keep@example.com", orgs.RoleMember)
		drop := inviteAs(f, f.admin, "drop@example.com", orgs.RoleMember)
		remove(f, f.owner, f.admin)
		list := f.env.LoginAs(f.owner).Get(invitationsPath)
		if !strings.Contains(list.Text(), "keep@example.com") || strings.Contains(list.Text(), "drop@example.com") {
			t.Errorf("pending list after removing the inviter of drop@example.com: %s", list.Text())
		}
		if strings.Contains(list.Text(), "unknown") {
			t.Errorf("the pending list shows an inviter-less row: %s", list.Text())
		}
		_ = keep
		_ = drop
	})
}
