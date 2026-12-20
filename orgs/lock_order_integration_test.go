//go:build integration

package orgs_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// S26b and its siblings: every write that hangs off an organization takes the
// organization row's lock before anything else, as DeleteOrganization does, so
// none of them can deadlock with a delete. Each shape races its write against
// the owner deleting the organization, many rounds on PostgreSQL, and requires
// that neither answers 5xx, that the delete succeeds, and that nothing of the
// organization is left behind.

type deleteRace struct {
	name string
	// allowed are the statuses the racing write may answer: its success and
	// the 404 of an organization the delete got to first.
	allowed []int
	// prepare sets the round up and returns the racing write.
	prepare func(t *testing.T, env *orgstest.Env, round int, organization orgs.Organization) func() int
}

func TestOrganizationDeleteRacingEveryWriteNeverAnswers5xx(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	olga, carol, dave := env.NewUser("olga"), env.NewUser("carol"), env.NewUser("dave")
	owner, ownerToo := env.LoginAs(olga), env.LoginAs(olga)
	joiner, member := env.LoginAs(carol), env.LoginAs(dave)
	for _, client := range []*orgstest.Client{owner, ownerToo, joiner, member} {
		client.CSRFToken()
	}

	invite := func(t *testing.T, slug, email string) (link, id string) {
		t.Helper()
		if page := owner.PostForm("/o/"+slug+"/invitations/", url.Values{"email": {email}, "role": {"member"}}); page.Status != http.StatusCreated {
			t.Fatalf("invite = %d", page.Status)
		}
		messages := env.Invitations()
		link = messages[len(messages)-1].URL
		if err := env.DB.Bun().NewRaw(
			"SELECT i.id FROM orgs_invitations i JOIN orgs_organizations o ON o.id = i.organization_id WHERE o.slug = ?", slug,
		).Scan(context.Background(), &id); err != nil {
			t.Fatal(err)
		}
		return link, id
	}

	shapes := []deleteRace{
		{"accept an invitation", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, _ *orgstest.Env, _ int, organization orgs.Organization) func() int {
				link, _ := invite(t, organization.Slug, "c@example.com")
				return func() int { return joiner.PostForm(link, url.Values{}).Status }
			}},
		{"revoke an invitation", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, _ *orgstest.Env, _ int, organization orgs.Organization) func() int {
				_, id := invite(t, organization.Slug, "c@example.com")
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/invitations/"+id+"/revoke/", url.Values{}).Status
				}
			}},
		{"create an invitation", []int{http.StatusCreated, http.StatusNotFound},
			func(t *testing.T, _ *orgstest.Env, _ int, organization orgs.Organization) func() int {
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/invitations/", url.Values{"email": {"n@example.com"}, "role": {"member"}}).Status
				}
			}},
		{"remove a member", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, env *orgstest.Env, _ int, organization orgs.Organization) func() int {
				env.AddMember(organization, dave, orgs.RoleMember)
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/members/"+dave.ID+"/remove/", url.Values{}).Status
				}
			}},
		{"a member leaves", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, env *orgstest.Env, _ int, organization orgs.Organization) func() int {
				env.AddMember(organization, dave, orgs.RoleMember)
				return func() int { return member.PostForm("/o/"+organization.Slug+"/leave/", url.Values{}).Status }
			}},
		{"change a member's role", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, env *orgstest.Env, _ int, organization orgs.Organization) func() int {
				env.AddMember(organization, dave, orgs.RoleMember)
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/members/"+dave.ID+"/role/", url.Values{"role": {"admin"}}).Status
				}
			}},
		{"rename the organization", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, _ *orgstest.Env, _ int, organization orgs.Organization) func() int {
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/settings/", url.Values{"name": {"Renamed"}}).Status
				}
			}},
		{"delete it a second time", []int{http.StatusSeeOther, http.StatusNotFound},
			func(t *testing.T, _ *orgstest.Env, _ int, organization orgs.Organization) func() int {
				return func() int {
					return ownerToo.PostForm("/o/"+organization.Slug+"/delete/", url.Values{"confirm": {organization.Slug}}).Status
				}
			}},
	}

	const rounds = 25
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			bad := 0
			for round := 0; round < rounds; round++ {
				slug := fmt.Sprintf("race-%d", round)
				organization := env.CreateOrganization(olga, "Race", slug+"-"+fmt.Sprint(len(shape.name)))
				write := shape.prepare(t, env, round, organization)
				var writeStatus, deleteStatus int
				invitationsRelease(
					func() { writeStatus = write() },
					func() {
						deleteStatus = owner.PostForm("/o/"+organization.Slug+"/delete/", url.Values{"confirm": {organization.Slug}}).Status
					},
				)
				allowedWrite := false
				for _, status := range shape.allowed {
					allowedWrite = allowedWrite || writeStatus == status
				}
				// Two deletes: exactly one of the pair is the 303, the other the 404.
				allowedDelete := deleteStatus == http.StatusSeeOther ||
					(shape.name == "delete it a second time" && deleteStatus == http.StatusNotFound)
				if !allowedWrite || !allowedDelete {
					bad++
					t.Logf("round %d: write=%d (allowed %v) delete=%d", round, writeStatus, shape.allowed, deleteStatus)
				}
				if shape.name == "delete it a second time" && writeStatus == deleteStatus {
					bad++
					t.Logf("round %d: both deletes answered %d, want one 303 and one 404", round, writeStatus)
				}
				var left int
				if err := env.DB.Bun().NewRaw(
					"SELECT (SELECT count(*) FROM orgs_organizations WHERE id = ?) + (SELECT count(*) FROM orgs_memberships WHERE organization_id = ?) + (SELECT count(*) FROM orgs_invitations WHERE organization_id = ?)",
					organization.ID, organization.ID, organization.ID,
				).Scan(context.Background(), &left); err != nil {
					t.Fatal(err)
				}
				if left != 0 {
					bad++
					t.Logf("round %d: %d rows of the deleted organization remain", round, left)
				}
			}
			if bad > 0 {
				t.Errorf("%d problems in %d rounds of %q racing a delete", bad, rounds, shape.name)
			}
		})
	}
}

// waitForALockWait blocks until some backend of the test database is waiting
// on a lock, or fails the test.
func waitForALockWait(t *testing.T, env *orgstest.Env) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := env.DB.Bun().NewRaw(
			"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'",
		).Scan(context.Background(), &waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the write never waited on the organization's lock: it did not take that lock first")
}

// The race tests above find a deadlock only when the timing lands on it. This
// one fixes the order. A transaction plays DeleteOrganization: it holds the
// organization row's lock and next removes the rows that hang off it. Each
// write is started while that lock is held and must wait on the organization
// row before touching any child row; if it touched a child row first (the
// invitation claim of AcceptInvitation before this change) it would hold that
// row while waiting for the organization, and the "delete" below would
// deadlock with it (40P01) instead of finishing.
func TestWritesTakeTheOrganizationLockBeforeAnyChildRow(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	olga, carol, dave := env.NewUser("olga"), env.NewUser("carol"), env.NewUser("dave")
	owner, joiner, member := env.LoginAs(olga), env.LoginAs(carol), env.LoginAs(dave)
	for _, client := range []*orgstest.Client{owner, joiner, member} {
		client.CSRFToken()
	}
	invite := func(t *testing.T, slug string) (link, id string) {
		t.Helper()
		if page := owner.PostForm("/o/"+slug+"/invitations/", url.Values{"email": {"c@example.com"}, "role": {"member"}}); page.Status != http.StatusCreated {
			t.Fatalf("invite = %d", page.Status)
		}
		messages := env.Invitations()
		link = messages[len(messages)-1].URL
		if err := env.DB.Bun().NewRaw(
			"SELECT i.id FROM orgs_invitations i JOIN orgs_organizations o ON o.id = i.organization_id WHERE o.slug = ?", slug,
		).Scan(context.Background(), &id); err != nil {
			t.Fatal(err)
		}
		return link, id
	}

	shapes := []struct {
		name string
		// waits is whether the write must wait for the organization lock. A
		// revoke is one UPDATE of the invitation row and never touches the
		// organization, so it finishes first.
		waits   bool
		prepare func(t *testing.T, organization orgs.Organization) func() int
		// want is the status once the organization is gone (or, for a write
		// that does not wait, its own success).
		want int
	}{
		{"accept an invitation", true, func(t *testing.T, o orgs.Organization) func() int {
			link, _ := invite(t, o.Slug)
			return func() int { return joiner.PostForm(link, url.Values{}).Status }
		}, http.StatusNotFound},
		{"create an invitation", true, func(t *testing.T, o orgs.Organization) func() int {
			return func() int {
				return owner.PostForm("/o/"+o.Slug+"/invitations/", url.Values{"email": {"n@example.com"}, "role": {"member"}}).Status
			}
		}, http.StatusNotFound},
		{"remove a member", true, func(t *testing.T, o orgs.Organization) func() int {
			env.AddMember(o, dave, orgs.RoleMember)
			return func() int { return owner.PostForm("/o/"+o.Slug+"/members/"+dave.ID+"/remove/", url.Values{}).Status }
		}, http.StatusNotFound},
		{"a member leaves", true, func(t *testing.T, o orgs.Organization) func() int {
			env.AddMember(o, dave, orgs.RoleMember)
			return func() int { return member.PostForm("/o/"+o.Slug+"/leave/", url.Values{}).Status }
		}, http.StatusNotFound},
		{"change a member's role", true, func(t *testing.T, o orgs.Organization) func() int {
			env.AddMember(o, dave, orgs.RoleMember)
			return func() int {
				return owner.PostForm("/o/"+o.Slug+"/members/"+dave.ID+"/role/", url.Values{"role": {"admin"}}).Status
			}
		}, http.StatusNotFound},
		{"rename the organization", true, func(t *testing.T, o orgs.Organization) func() int {
			return func() int { return owner.PostForm("/o/"+o.Slug+"/settings/", url.Values{"name": {"Renamed"}}).Status }
		}, http.StatusNotFound},
		{"delete it again", true, func(t *testing.T, o orgs.Organization) func() int {
			return func() int {
				return owner.PostForm("/o/"+o.Slug+"/delete/", url.Values{"confirm": {o.Slug}}).Status
			}
		}, http.StatusNotFound},
		{"revoke an invitation", false, func(t *testing.T, o orgs.Organization) func() int {
			_, id := invite(t, o.Slug)
			return func() int { return owner.PostForm("/o/"+o.Slug+"/invitations/"+id+"/revoke/", url.Values{}).Status }
		}, http.StatusSeeOther},
	}

	for index, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			organization := env.CreateOrganization(olga, "Locked", fmt.Sprintf("locked-%d", index))
			write := shape.prepare(t, organization)

			ctx := context.Background()
			// The delete runs at READ COMMITTED whatever the ambient default is:
			// this test holds the organization lock by hand to order the two
			// writes, and a snapshot taken at the lock would make the hand-held
			// transaction itself fail with 40001 once the revoke commits.
			deleter, err := env.DB.Bun().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			defer deleter.Rollback()
			var locked string
			if err := deleter.NewRaw("SELECT id FROM orgs_organizations WHERE id = ? FOR UPDATE", organization.ID).Scan(ctx, &locked); err != nil {
				t.Fatal(err)
			}

			status := make(chan int, 1)
			go func() { status <- write() }()
			if shape.waits {
				waitForALockWait(t, env)
			} else if got := <-status; got != shape.want {
				t.Fatalf("%s answered %d while the organization row was locked, want %d without waiting", shape.name, got, shape.want)
			}

			// The delete: the organization row, which cascades to its children.
			if _, err := deleter.NewRaw("DELETE FROM orgs_organizations WHERE id = ?", organization.ID).Exec(ctx); err != nil {
				t.Fatalf("delete while %s: %v", shape.name, err)
			}
			if err := deleter.Commit(); err != nil {
				t.Fatalf("commit of the delete while %s: %v", shape.name, err)
			}
			if shape.waits {
				select {
				case got := <-status:
					if got != shape.want {
						t.Errorf("%s answered %d once the organization was gone, want %d", shape.name, got, shape.want)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("%s never answered after the organization was deleted", shape.name)
				}
			}
		})
	}
}
