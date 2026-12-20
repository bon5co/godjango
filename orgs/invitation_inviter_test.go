// Destination: orgs/H1_invitation_outlives_inviter_test.go, package orgs_test.
//
// Hypothesis H1 (the contract is silent, so this is a design question, not a confirmed
// violation): a pending invitation keeps its role grant after the member who
// created it is removed. orgs_invitations.invited_by_id only goes NULL when the
// USER row is deleted (ON DELETE SET NULL), and RemoveMember does not touch
// invitations. An admin who is removed from an organization (for example
// because their account was abused) therefore leaves behind every link they
// minted; whoever holds one still joins with the invited role, including the
// admin role, after the removal. S3b has the same shape for the owner role: an
// owner who creates an owner invitation and is then demoted still grants it.
//
// Run:
//
//	go test -count=1 -run 'TestH1' -v ./orgs/
package orgs_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestH1InvitationsMintedByARemovedAdminAreNotUsable(t *testing.T) {
	env := orgstest.New(t)
	alice, bob, mallory := env.NewUser("alice"), env.NewUser("bob"), env.NewUser("mallory")
	acme := env.CreateOrganization(alice, "Acme", "acme")
	env.AddMember(acme, bob, orgs.RoleAdmin)

	// bob (admin) invites an accomplice as admin and keeps the link.
	page := env.LoginAs(bob).PostForm("/o/acme/invitations/", url.Values{
		"email": {"accomplice@example.com"}, "role": {"admin"},
	})
	if page.Status != http.StatusCreated {
		t.Fatalf("invite = %d", page.Status)
	}
	messages := env.Invitations()
	link := messages[len(messages)-1].URL

	// alice (owner) removes bob.
	if removed := env.LoginAs(alice).PostForm("/o/acme/members/"+bob.ID+"/remove/", url.Values{}); removed.Status != http.StatusSeeOther {
		t.Fatalf("remove = %d", removed.Status)
	}

	// The accomplice accepts afterwards.
	accept := env.LoginAs(mallory).PostForm(link, url.Values{})
	membership, err := env.Store.Membership(t.Context(), acme.ID, mallory.ID)
	if accept.Status == http.StatusSeeOther && err == nil {
		t.Errorf("after bob was removed, his invitation still made mallory %s of %s (accept answered %d); want the invitation refused (404 %q)",
			membership.Role, acme.Slug, accept.Status, "This invitation is no longer valid.")
	}
	_ = strings.TrimSpace
}
