//go:build integration

// Destination: orgs/R2F1_pool_level_writes_isolation_test.go, package orgs_test.
//
// Finding R2-F1: the round-1 fix for F3 sets READ COMMITTED inside Store.RunInTx
// only (orgs/store.go:53-68). Two writes never go through it:
//   - Store.RenameOrganization (orgs/store_lifecycle.go:12-20), one UPDATE on the pool;
//   - Store.RevokeInvitation (orgs/store_invitations.go:199-208), one conditional UPDATE on the pool.
//
// A single statement still runs in a transaction of the database's default
// isolation. Under REPEATABLE READ or SERIALIZABLE, an UPDATE that waits for a
// row lock held by a concurrent transaction and then finds the row deleted (or
// changed) fails with 40001 instead of matching zero rows, so both handlers
// answer 500 where READ COMMITTED answers 404. the organizations contract (S3f) says the store sets the
// isolation it relies on explicitly whatever the database default is, S26b and
// docs/organizations.md ("a revoke ... racing a delete likewise end in success
// or 404") promise no 5xx.
//
// The test holds the competing transaction open by hand, so it is deterministic:
// no timing race is needed.
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://postgres@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR2F1' -v ./orgs/
package orgs_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func r2f1WithDefaultIsolation(t *testing.T, isolation string) {
	t.Helper()
	base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	if isolation == "" {
		return
	}
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	t.Setenv("GODJANGO_TEST_DATABASE_URL", base+separator+"default_transaction_isolation="+url.QueryEscape(isolation))
}

// r2f1WaitForLockWait blocks until some backend of this database waits for a lock.
func r2f1WaitForLockWait(t *testing.T, env *orgstest.Env) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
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
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the request never waited for the competing transaction's row lock")
}

func TestR2F1PoolLevelWritesAnswer404NotFiveHundredWhateverTheDefaultIsolation(t *testing.T) {
	for _, isolation := range []string{"", "repeatable read", "serializable"} {
		name := isolation
		if name == "" {
			name = "server default (control: read committed)"
		}
		t.Run(name, func(t *testing.T) {
			r2f1WithDefaultIsolation(t, isolation)
			ctx := context.Background()

			t.Run("rename racing the delete of its organization", func(t *testing.T) {
				env := orgstest.New(t, orgstest.Postgres())
				olga := env.NewUser("olga")
				acme := env.CreateOrganization(olga, "Acme", "acme")
				client := env.LoginAs(olga)
				client.CSRFToken()

				competing, err := env.DB.Bun().BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer competing.Rollback()
				// The delete another owner is running, not yet committed.
				if _, err := competing.ExecContext(ctx, "DELETE FROM orgs_organizations WHERE id = ?", acme.ID); err != nil {
					t.Fatal(err)
				}
				status := make(chan int, 1)
				go func() {
					status <- client.PostForm("/o/acme/settings/", url.Values{"name": {"Renamed"}}).Status
				}()
				r2f1WaitForLockWait(t, env)
				if err := competing.Commit(); err != nil {
					t.Fatal(err)
				}
				if got := <-status; got != http.StatusNotFound {
					t.Errorf("rename answered %d after the organization was deleted under it, want 404 (default_transaction_isolation=%q)", got, isolation)
				}
			})

			t.Run("revoke racing the accept of the same invitation", func(t *testing.T) {
				env := orgstest.New(t, orgstest.Postgres())
				olga, mallory := env.NewUser("olga"), env.NewUser("mallory")
				acme := env.CreateOrganization(olga, "Acme", "acme")
				client := env.LoginAs(olga)
				client.CSRFToken()
				page := client.PostForm("/o/acme/invitations/", url.Values{"email": {"m@example.com"}, "role": {"member"}})
				if page.Status != http.StatusCreated {
					t.Fatalf("create invitation: %d", page.Status)
				}
				pending, err := env.Store.PendingInvitations(ctx, acme.ID, time.Now())
				if err != nil || len(pending) != 1 {
					t.Fatalf("pending invitations: %v %v", pending, err)
				}
				id := pending[0].Invitation.ID

				competing, err := env.DB.Bun().BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer competing.Rollback()
				// What an accept of this invitation does first, not yet committed.
				if _, err := competing.ExecContext(ctx,
					"UPDATE orgs_invitations SET accepted_at = now(), accepted_by_id = ? WHERE id = ?", mallory.ID, id); err != nil {
					t.Fatal(err)
				}
				status := make(chan int, 1)
				go func() {
					status <- client.PostForm("/o/acme/invitations/"+id+"/revoke/", nil).Status
				}()
				r2f1WaitForLockWait(t, env)
				if err := competing.Commit(); err != nil {
					t.Fatal(err)
				}
				if got := <-status; got != http.StatusNotFound {
					t.Errorf("revoke answered %d for an invitation accepted under it, want 404 (default_transaction_isolation=%q)", got, isolation)
				}
			})
		})
	}
}

var _ = orgs.RoleOwner
