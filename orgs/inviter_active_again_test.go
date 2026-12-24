package orgs_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestAnInvitationFollowsWhetherItsInviterIsActive(t *testing.T) {
	ctx := context.Background()
	keepEachEnvironment(t, func(t *testing.T, env *orgstest.Env) {
		olga, bob, mallory := env.NewUser("olga"), env.NewUser("bob"), env.NewUser("mallory")
		acme := env.CreateOrganization(olga, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleAdmin)
		invite := func(email, inviter string) string {
			t.Helper()
			_, token, err := env.Store.CreateInvitation(ctx, orgs.NewInvitation{
				OrganizationID: acme.ID, Email: email, Role: orgs.RoleMember, InvitedByID: inviter, Now: time.Now(),
			})
			if err != nil {
				t.Fatal(err)
			}
			return token
		}
		token := invite("mallory@example.com", bob.ID)
		invite("other@example.com", olga.ID)
		setActive := func(active bool) {
			t.Helper()
			if _, err := env.DB.Bun().NewRaw("UPDATE auth_users SET is_active = ? WHERE id = ?", active, bob.ID).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		pending := func(at time.Time) int {
			t.Helper()
			listed, err := env.Store.PendingInvitations(ctx, acme.ID, at)
			if err != nil {
				t.Fatal(err)
			}
			return len(listed)
		}
		owner, joiner, visitor := env.LoginAs(olga), env.LoginAs(mallory), env.Anonymous()
		link := "/invitations/" + token + "/"

		setActive(false)
		if got := pending(time.Now()); got != 1 {
			t.Errorf("pending = %d, want the active inviter's alone", got)
		}
		page := owner.Get("/o/acme/invitations/")
		if page.Contains("mallory@example.com") || !page.Contains("other@example.com") {
			t.Errorf("invitations page lists the wrong ones: %s", page.Text())
		}
		for who, client := range map[string]*orgstest.Client{"a visitor": visitor, "a user": joiner} {
			if got := client.Get(link).Status; got != http.StatusNotFound {
				t.Errorf("the link for %s = %d, want 404", who, got)
			}
		}
		if _, err := env.Store.InvitationByToken(ctx, token, time.Now()); !errors.Is(err, orgs.ErrNotFound) {
			t.Errorf("InvitationByToken = %v", err)
		}
		if _, err := env.Store.AcceptInvitation(ctx, token, mallory.ID, time.Now()); !errors.Is(err, orgs.ErrNotFound) {
			t.Errorf("AcceptInvitation = %v", err)
		}

		setActive(true)
		later := time.Now().Add(orgs.InvitationLifetime + time.Minute)
		if got := pending(later); got != 0 {
			t.Errorf("pending after its seven days = %d", got)
		}
		if _, err := env.Store.InvitationByToken(ctx, token, later); !errors.Is(err, orgs.ErrNotFound) {
			t.Errorf("InvitationByToken after its seven days = %v", err)
		}
		if got := pending(time.Now()); got != 2 {
			t.Errorf("pending once the inviter is back = %d, want 2", got)
		}
		if got := joiner.Get(link).Status; got != http.StatusOK {
			t.Errorf("the link once the inviter is back = %d, want 200", got)
		}
		if got := joiner.PostForm(link, url.Values{}).Status; got != http.StatusSeeOther {
			t.Errorf("accepting it = %d, want 303", got)
		}
	})
}

// The Members page offers what the last-owner rule, counting active owners,
// still allows.
func TestMembersPageCountsActiveOwners(t *testing.T) {
	keepEachEnvironment(t, func(t *testing.T, env *orgstest.Env) {
		olga, bob := env.NewUser("olga"), env.NewUser("bob")
		acme := env.CreateOrganization(olga, "Acme", "acme")
		env.AddMember(acme, bob, orgs.RoleOwner)
		browser := env.LoginAs(olga)
		offers := func() (leave, demoteSelf, removeOther, demoteOther bool) {
			page := browser.Get("/o/acme/members/")
			_, leave = page.Form("/o/acme/leave/")
			_, demoteSelf = page.Form("/o/acme/members/" + olga.ID + "/role/")
			_, removeOther = page.Form("/o/acme/members/" + bob.ID + "/remove/")
			_, demoteOther = page.Form("/o/acme/members/" + bob.ID + "/role/")
			return leave, demoteSelf, removeOther, demoteOther
		}
		if leave, self, remove, other := offers(); !leave || !self || !remove || !other {
			t.Errorf("two active owners: leave %v, own role %v, remove %v, other role %v", leave, self, remove, other)
		}
		if _, err := env.DB.Bun().NewRaw("UPDATE auth_users SET is_active = ? WHERE id = ?", false, bob.ID).
			Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
		if leave, self, remove, other := offers(); leave || self || !remove || !other {
			t.Errorf("other owner deactivated: leave %v, own role %v, remove %v, other role %v", leave, self, remove, other)
		}
		for name, path := range map[string]string{"leave": "/o/acme/leave/", "demotion": "/o/acme/members/" + olga.ID + "/role/"} {
			page := browser.PostForm(path, url.Values{"role": {"admin"}})
			if page.Status != http.StatusUnprocessableEntity || !page.Contains(orgs.ErrLastOwner.Error()) {
				t.Errorf("%s of the last active owner = %d", name, page.Status)
			}
		}
		if got := browser.PostForm("/o/acme/members/"+bob.ID+"/remove/", url.Values{}).Status; got != http.StatusSeeOther {
			t.Errorf("removing the deactivated owner = %d, want 303", got)
		}
	})
}
