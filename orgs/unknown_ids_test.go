package orgs_test

import (
	"context"
	"errors"
	"github.com/bon5co/godjango/orgs"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Every id a Store method takes: text that is not a UUID answers like a UUID
// nothing has.
func TestStoreAnswersAMalformedIDLikeAMissingOne(t *testing.T) {
	ctx := context.Background()
	const missing = "00000000-0000-0000-0000-000000000000"
	bad := []string{missing, "", "42", "acme", "00000000-0000-0000-0000-00000000000g", "1\x002", "' OR '1'='1"}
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
		notFound := func(name string, err error) {
			t.Helper()
			if !errors.Is(err, orgs.ErrNotFound) {
				t.Errorf("%s = %v, want ErrNotFound", name, err)
			}
		}
		for _, id := range bad {
			t.Run(id, func(t *testing.T) {
				_, err := env.store.OrganizationByID(ctx, id)
				notFound("OrganizationByID", err)
				_, err = env.store.PersonalOrganization(ctx, id)
				notFound("PersonalOrganization", err)
				_, err = env.store.Membership(ctx, id, olga.ID)
				notFound("Membership of an organization", err)
				_, err = env.store.Membership(ctx, acme.ID, id)
				notFound("Membership of a user", err)

				memberships, err := env.store.UserMemberships(ctx, id)
				if err != nil || len(memberships) != 0 {
					t.Errorf("UserMemberships = %v, %v", memberships, err)
				}
				members, err := env.store.Members(ctx, id)
				if err != nil || len(members) != 0 {
					t.Errorf("Members = %v, %v", members, err)
				}
				owners, err := env.store.CountOwners(ctx, id)
				if err != nil || owners != 0 {
					t.Errorf("CountOwners = %d, %v", owners, err)
				}
				pending, err := env.store.PendingInvitations(ctx, id, now)
				if err != nil || len(pending) != 0 {
					t.Errorf("PendingInvitations = %v, %v", pending, err)
				}

				notFound("AddMembership to an organization", env.store.AddMembership(ctx, id, bob.ID, orgs.RoleMember))
				notFound("AddMembership of a user", env.store.AddMembership(ctx, acme.ID, id, orgs.RoleMember))
				_, err = env.store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Ghost", OwnerID: id})
				notFound("CreateOrganization", err)
				_, _, err = env.store.CreateInvitation(ctx, orgs.NewInvitation{
					OrganizationID: id, Email: "x@example.com", Role: orgs.RoleMember, InvitedByID: olga.ID, Now: now,
				})
				notFound("CreateInvitation into an organization", err)
				if id != "" { // no inviter
					_, _, err = env.store.CreateInvitation(ctx, orgs.NewInvitation{
						OrganizationID: acme.ID, Email: "x@example.com", Role: orgs.RoleMember, InvitedByID: id, Now: now,
					})
					notFound("CreateInvitation by a user", err)
				}
				notFound("RevokeInvitation of an organization", env.store.RevokeInvitation(ctx, id, invitation.ID, now))
				notFound("RevokeInvitation", env.store.RevokeInvitation(ctx, acme.ID, id, now))
				_, err = env.store.AcceptInvitation(ctx, token, id, now)
				notFound("AcceptInvitation", err)
				notFound("RenameOrganization", env.store.RenameOrganization(ctx, id, "Other"))
				notFound("DeleteOrganization", env.store.DeleteOrganization(ctx, id))
				notFound("ChangeMemberRole", env.store.ChangeMemberRole(ctx, acme.ID, olga.ID, id, orgs.RoleAdmin, nil))
				notFound("RemoveMember", env.store.RemoveMember(ctx, id, olga.ID, bob.ID, nil))
				notFound("LeaveOrganization", env.store.LeaveOrganization(ctx, acme.ID, id, nil))
				notFound("SetOwner", env.store.SetOwner(ctx, acme.ID, id))
			})
		}
		// Nothing was written by any of it.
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

// Another spelling of an id that exists finds the row on both databases.
func TestStoreReadsAnyWayOfWritingAnID(t *testing.T) {
	ctx := context.Background()
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga := env.user("olga")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner})
		spellings := func(id string) []string {
			return []string{strings.ToUpper(id), "{" + id + "}", "urn:uuid:" + id, strings.ReplaceAll(id, "-", "")}
		}
		want, err := env.store.OrganizationByID(ctx, acme.ID)
		if err != nil {
			t.Fatal(err)
		}
		for index, spelled := range spellings(acme.ID) {
			user := spellings(olga.ID)[index]
			found, err := env.store.OrganizationByID(ctx, spelled)
			if err != nil || !reflect.DeepEqual(found, want) {
				t.Errorf("OrganizationByID(%q) = %+v, %v", spelled, found, err)
			}
			if _, err := env.store.Membership(ctx, spelled, user); err != nil {
				t.Errorf("Membership(%q, %q) = %v", spelled, user, err)
			}
			members, err := env.store.Members(ctx, spelled)
			if err != nil || len(members) != 1 {
				t.Errorf("Members(%q) = %v, %v", spelled, members, err)
			}
			memberships, err := env.store.UserMemberships(ctx, user)
			if err != nil || len(memberships) != 2 {
				t.Errorf("UserMemberships(%q) = %v, %v", user, memberships, err)
			}
			if owners, err := env.store.CountOwners(ctx, spelled); err != nil || owners != 1 {
				t.Errorf("CountOwners(%q) = %d, %v", spelled, owners, err)
			}
		}
	})
}
