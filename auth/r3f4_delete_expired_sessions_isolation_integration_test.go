//go:build integration

// Destination: auth/R3F4_delete_expired_sessions_isolation_integration_test.go, package auth_test.
//
// Finding R3-F4: the round-2 fix for R2-F4 moved the session writes of
// web.SessionStore (save, delete) into a READ COMMITTED transaction so that a
// session write racing another write of the same session row does not fail with
// 40001 under a REPEATABLE READ or SERIALIZABLE default. The third write the auth
// session store has, auth.BunStore.DeleteExpiredSessions
// (auth/session_store.go:72-81, the sweep an application runs from a job), is
// still one statement on the pool at the database's default isolation. An expired
// session is exactly the row the request path deletes when it finds it
// (SessionStore.FindCtx -> DeleteCtx), so the sweep and a request race on the same
// rows; under REPEATABLE READ / SERIALIZABLE the sweep that waited for the
// request's delete finds the row gone and fails with "could not serialize access
// due to concurrent delete" (40001) where READ COMMITTED matches nothing and
// succeeds.
//
// The competing delete is held open by hand, so there is no timing race.
//
// Run (from the checkout root, at 44591f0c89f0897c1e99c74ae20966a148edaa50):
//
//	cp /Volumes/ks2tb/Projects/godjango_runs/orgs/review-3/failing-tests/R3F4_delete_expired_sessions_isolation_integration_test.go auth/
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR3F4' -v ./auth/
//	rm auth/R3F4_delete_expired_sessions_isolation_integration_test.go
package auth_test

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestR3F4DeleteExpiredSessionsDoesNotFailWhenARequestDeletedTheRowFirst(t *testing.T) {
	for _, level := range []string{"", "repeatable read", "serializable"} {
		name := level
		if name == "" {
			name = "server default (control: read committed)"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
			if base == "" {
				t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
			}
			parsed, err := url.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			query := parsed.Query()
			query.Del("default_transaction_isolation")
			if level != "" {
				query.Set("default_transaction_isolation", level)
			}
			parsed.RawQuery = query.Encode()
			t.Setenv("GODJANGO_TEST_DATABASE_URL", parsed.String())
			db := testdb.Postgres(t, auth.App)
			store := auth.NewBunStore(db)

			past := time.Now().Add(-time.Hour)
			if err := store.SaveSession(ctx, auth.StoredSession{Key: "dead", Data: []byte("x"), ExpiresAt: past}); err != nil {
				t.Fatal(err)
			}

			// What the request path does when it finds the expired session: a
			// delete in a READ COMMITTED transaction, here held open.
			request, err := db.Bun().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := request.NewRaw("DELETE FROM auth_sessions WHERE session_key = 'dead'").Exec(ctx); err != nil {
				t.Fatal(err)
			}

			swept := make(chan error, 1)
			go func() {
				_, err := store.DeleteExpiredSessions(ctx, time.Now())
				swept <- err
			}()
			// Wait until the sweep is blocked on the request's row lock.
			deadline := time.Now().Add(10 * time.Second)
			for {
				var waiting int
				if err := db.Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%auth_sessions%'`).Scan(ctx, &waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the sweep never blocked on the request's delete")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := request.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-swept; err != nil {
				t.Errorf("DeleteExpiredSessions failed after a request deleted the same expired session first (default_transaction_isolation=%q), want success with nothing left to delete: %v", level, err)
			}
		})
	}
}
