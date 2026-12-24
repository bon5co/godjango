package orgs_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
)

// An id with anything but braces around it is not the id of anything, on every
// method that takes one.
func TestStoreTakesNoWrappedTextForAnID(t *testing.T) {
	ctx := context.Background()
	lateWraps := []func(string) string{
		func(id string) string { return "x" + id + "y" },
		func(id string) string { return "(" + id + ")" },
		func(id string) string { return " " + id + " " },
		func(id string) string { return "{" + id + ")" },
		func(id string) string { return "'" + id + "'" },
	}
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga, bob := env.user("olga"), env.user("bob")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner})
		now := time.Now()
		invitation, token, err := env.store.CreateInvitation(ctx, orgs.NewInvitation{
			OrganizationID: acme.ID, Email: "bob@example.com", Role: orgs.RoleMember, InvitedByID: olga.ID, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		notFound := func(name, id string, err error) {
			t.Helper()
			if !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("%s of %q = %v, want ErrNotFound", name, id, err)
			}
		}
		for _, wrap := range lateWraps {
			organization, user := wrap(acme.ID), wrap(olga.ID)
			_, err := env.store.OrganizationByID(ctx, organization)
			notFound("OrganizationByID", organization, err)
			_, err = env.store.PersonalOrganization(ctx, user)
			notFound("PersonalOrganization", user, err)
			_, err = env.store.Membership(ctx, organization, olga.ID)
			notFound("Membership", organization, err)
			if members, err := env.store.Members(ctx, organization); err != nil || len(members) != 0 {
				t.Errorf("Members(%q) = %v, %v", organization, members, err)
			}
			if memberships, err := env.store.UserMemberships(ctx, user); err != nil || len(memberships) != 0 {
				t.Errorf("UserMemberships(%q) = %v, %v", user, memberships, err)
			}
			if owners, err := env.store.CountOwners(ctx, organization); err != nil || owners != 0 {
				t.Errorf("CountOwners(%q) = %d, %v", organization, owners, err)
			}
			if pending, err := env.store.PendingInvitations(ctx, organization, now); err != nil || len(pending) != 0 {
				t.Errorf("PendingInvitations(%q) = %v, %v", organization, pending, err)
			}
			notFound("AddMembership", organization, env.store.AddMembership(ctx, organization, bob.ID, orgs.RoleMember))
			_, err = env.store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Ghost", OwnerID: user})
			notFound("CreateOrganization", user, err)
			notFound("RevokeInvitation", invitation.ID, env.store.RevokeInvitation(ctx, acme.ID, wrap(invitation.ID), now))
			_, err = env.store.AcceptInvitation(ctx, token, wrap(bob.ID), now)
			notFound("AcceptInvitation", wrap(bob.ID), err)
			notFound("RenameOrganization", organization, env.store.RenameOrganization(ctx, organization, "Other"))
			notFound("SetOwner", organization, env.store.SetOwner(ctx, organization, bob.ID))
			notFound("ChangeMemberRole", organization,
				env.store.ChangeMemberRole(ctx, organization, olga.ID, olga.ID, orgs.RoleAdmin, nil))
			notFound("LeaveOrganization", organization, env.store.LeaveOrganization(ctx, organization, olga.ID, nil))
			notFound("DeleteOrganization", organization, env.store.DeleteOrganization(ctx, organization))
		}
		found, err := env.store.OrganizationByID(ctx, acme.ID)
		if err != nil || found.Name != "acme" {
			t.Fatalf("the organization is %+v, %v", found, err)
		}
		for query, want := range map[string]int{
			"SELECT count(*) FROM orgs_organizations":                                                3,
			"SELECT count(*) FROM orgs_memberships":                                                  3,
			"SELECT count(*) FROM orgs_invitations WHERE accepted_at IS NULL AND revoked_at IS NULL": 1,
		} {
			if got := env.count(query); got != want {
				t.Errorf("%s = %d, want %d", query, got, want)
			}
		}
	})
}
