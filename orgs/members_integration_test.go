//go:build integration

package orgs_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestMembersOnPostgres(t *testing.T) { runMembersContract(t, 15, orgstest.Postgres()) }

func TestMembersStoreOnPostgres(t *testing.T) { runMembersStoreContract(t, orgstest.Postgres()) }

// TestMembersWritesWaitForTheOrganizationRowLock holds SELECT ... FOR UPDATE
// on the organization row in a transaction of the test's own and shows that
// each of the three writes waits for it: its decision does not run, and the
// call does not return, until the lock is released. This is the PostgreSQL
// half of the S3d guarantee; the two-owners races above prove the effect.
func TestMembersWritesWaitForTheOrganizationRowLock(t *testing.T) {
	fixture := newMembersFixture(t, orgstest.Postgres())
	store := fixture.env.Store
	ctx := context.Background()

	for name, write := range map[string]func(organization orgs.Organization, decide func(orgs.MemberFacts) error) error{
		"ChangeMemberRole": func(organization orgs.Organization, decide func(orgs.MemberFacts) error) error {
			return store.ChangeMemberRole(ctx, organization.ID, fixture.user("olga").ID, fixture.user("mona").ID, orgs.RoleAdmin, decide)
		},
		"RemoveMember": func(organization orgs.Organization, decide func(orgs.MemberFacts) error) error {
			return store.RemoveMember(ctx, organization.ID, fixture.user("olga").ID, fixture.user("mona").ID, decide)
		},
		"LeaveOrganization": func(organization orgs.Organization, decide func(orgs.MemberFacts) error) error {
			return store.LeaveOrganization(ctx, organization.ID, fixture.user("mona").ID, decide)
		},
	} {
		t.Run(name, func(t *testing.T) {
			organization := fixture.organization(membersAs("olga", membersOwnerRole), membersAs("mona", membersMemberRole))

			locker, err := fixture.env.DB.Bun().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer locker.Rollback() //nolint:errcheck // already committed on the happy path
			if _, err := locker.ExecContext(ctx, "SELECT id FROM orgs_organizations WHERE id = ? FOR UPDATE", organization.ID); err != nil {
				t.Fatal(err)
			}

			entered := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- write(organization, func(orgs.MemberFacts) error {
					close(entered)
					return nil
				})
			}()
			select {
			case <-entered:
				t.Fatal("the decision ran while another transaction held the organization row lock")
			case err := <-done:
				t.Fatalf("the write returned (%v) while another transaction held the organization row lock", err)
			case <-time.After(500 * time.Millisecond):
			}

			if err := locker.Commit(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("after the lock was released: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the write did not finish after the lock was released")
			}
			select {
			case <-entered:
			default:
				t.Error("the decision never ran")
			}
		})
	}
}
