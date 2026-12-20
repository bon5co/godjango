//go:build integration

package web

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

// R2-F4: the session store's save and delete are single pool-level statements.
// Under a REPEATABLE READ or SERIALIZABLE default_transaction_isolation such a
// statement fails with 40001 when it waited for a row that another request of the
// same session committed first, and scs turns that into a 500 for a request
// whose page had rendered. At READ COMMITTED the statement waits and applies.
// auth.BunStore therefore runs SaveSession and DeleteSession in a transaction
// opened READ COMMITTED on PostgreSQL (S3f, R3-F1), and SessionStore writes
// through the store it was given.
//
// The competing transaction is held open by hand, so no timing race is needed.

// sessionIsolationDB opens a migrated throwaway schema whose connections carry
// the given default_transaction_isolation ("" leaves the server default).
func sessionIsolationDB(t *testing.T, isolation string) *database.DB {
	t.Helper()
	baseDSN := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	ctx := context.Background()
	admin, err := database.Open(ctx, database.DefaultConfig(baseDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	schema := fmt.Sprintf("godjango_websession_%d", time.Now().UnixNano())
	quotedSchema := `"` + schema + `"`
	if _, err := admin.Bun().ExecContext(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Bun().ExecContext(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE") })
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	// The subtest owns the isolation: an ambient default in the DSN is removed
	// so that the control run really is the server default.
	query.Del("default_transaction_isolation")
	if isolation != "" {
		query.Set("default_transaction_isolation", isolation)
	}
	parsed.RawQuery = query.Encode()
	db, err := database.Open(ctx, database.DefaultConfig(parsed.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	configured, err := project.New(webIntegrationSettings{}, auth.App)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := migrations.Collect(configured)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	want := isolation
	if want == "" {
		want = "read committed"
	}
	var got string
	if err := db.Bun().NewRaw("SHOW default_transaction_isolation").Scan(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("default_transaction_isolation = %q, want %q: the test setup did not reach the database", got, want)
	}
	return db
}

// waitForSessionLockWait blocks until a backend waits for a lock in a statement
// that names the session key (the store formats its values into the SQL).
func waitForSessionLockWait(t *testing.T, db *database.DB, key string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var waiting int
		if err := db.Bun().NewRaw(
			"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND position(? in query) > 0",
			key,
		).Scan(context.Background(), &waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the session write never waited for the competing transaction's row lock")
}

func TestSessionStoreWritesSucceedWhenTheRowIsBusyWhateverTheDefaultIsolation(t *testing.T) {
	for _, isolation := range []string{"", "repeatable read", "serializable"} {
		name := isolation
		if name == "" {
			name = "server default (control: read committed)"
		}
		t.Run(name, func(t *testing.T) {
			db := sessionIsolationDB(t, isolation)
			ctx := context.Background()
			store, err := NewSessionStore(auth.NewBunStore(db))
			if err != nil {
				t.Fatal(err)
			}
			future := time.Now().Add(time.Hour)

			// busy holds the session row's lock the way another request of the
			// same session saving it would, and releases it once the write under
			// test is waiting on it.
			busy := func(t *testing.T, key string, write func() error) error {
				t.Helper()
				competing, err := db.Bun().BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer competing.Rollback()
				if _, err := competing.ExecContext(ctx, "UPDATE auth_sessions SET expires_at = expires_at WHERE session_key = ?", key); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- write() }()
				waitForSessionLockWait(t, db, key)
				if err := competing.Commit(); err != nil {
					t.Fatal(err)
				}
				return <-done
			}

			t.Run("save", func(t *testing.T) {
				key := "save-busy-" + fmt.Sprint(time.Now().UnixNano())
				if err := store.CommitCtx(ctx, key, []byte("first"), future); err != nil {
					t.Fatal(err)
				}
				err := busy(t, key, func() error { return store.CommitCtx(ctx, key, []byte("second"), future) })
				if err != nil {
					t.Errorf("save of a session row another request committed first failed (default_transaction_isolation=%q), want success: %v", isolation, err)
				}
				data, found, err := store.FindCtx(ctx, key)
				if err != nil || !found || !bytes.Equal(data, []byte("second")) {
					t.Errorf("session row after the save = %q found=%v err=%v, want the later save to win with %q", data, found, err, "second")
				}
			})

			t.Run("delete", func(t *testing.T) {
				key := "delete-busy-" + fmt.Sprint(time.Now().UnixNano())
				if err := store.CommitCtx(ctx, key, []byte("first"), future); err != nil {
					t.Fatal(err)
				}
				err := busy(t, key, func() error { return store.DeleteCtx(ctx, key) })
				if err != nil {
					t.Errorf("delete of a session row another request committed first failed (default_transaction_isolation=%q), want success: %v", isolation, err)
				}
				if _, found, err := store.FindCtx(ctx, key); err != nil || found {
					t.Errorf("session row after the delete: found=%v err=%v, want it gone", found, err)
				}
			})

			t.Run("find deletes an expired row", func(t *testing.T) {
				key := "expired-busy-" + fmt.Sprint(time.Now().UnixNano())
				if err := store.CommitCtx(ctx, key, []byte("first"), time.Now().Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
				var found bool
				err := busy(t, key, func() error {
					var err error
					_, found, err = store.FindCtx(ctx, key)
					return err
				})
				if err != nil {
					t.Errorf("find of an expired session row another request committed first failed (default_transaction_isolation=%q), want success: %v", isolation, err)
				}
				if found {
					t.Error("find reported an expired session row as found")
				}
				var remaining int
				if err := db.Bun().NewRaw("SELECT count(*) FROM auth_sessions WHERE session_key = ?", key).Scan(ctx, &remaining); err != nil || remaining != 0 {
					t.Errorf("rows left for the expired session = %d err=%v, want 0", remaining, err)
				}
			})
		})
	}
}
