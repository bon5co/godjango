//go:build integration

package auth_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// The session writes of auth.BunStore run READ COMMITTED on PostgreSQL whatever
// the database's default_transaction_isolation is (R2-F4, R3-F1, R3-F4), and
// RunInTx does so only for a store with a user-created hook (R3-F2).

// isolationDB opens a migrated throwaway schema whose connections carry the
// given default_transaction_isolation ("" is the server default).
func isolationDB(t *testing.T, level string) *database.DB {
	t.Helper()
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
	want := level
	if want == "" {
		want = "read committed"
	}
	var got string
	if err := db.Bun().NewRaw("SHOW default_transaction_isolation").Scan(context.Background(), &got); err != nil || got != want {
		t.Fatalf("default_transaction_isolation = %q err %v, want %q: the setting did not reach the database", got, err, want)
	}
	return db
}

func isolationLevels() []string { return []string{"", "repeatable read", "serializable"} }

func isolationName(level string) string {
	if level == "" {
		return "server default (control: read committed)"
	}
	return level
}

func TestSaveAndDeleteSessionSucceedWhenTheRowIsBusyWhateverTheDefaultIsolation(t *testing.T) {
	for _, level := range isolationLevels() {
		t.Run(isolationName(level), func(t *testing.T) {
			ctx := context.Background()
			db := isolationDB(t, level)
			store := auth.NewBunStore(db)
			future := time.Now().Add(time.Hour)

			// busy holds the session row's lock the way another request of the
			// same session would, and releases it once write is waiting for it.
			busy := func(key string, write func() error) error {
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
				deadline := time.Now().Add(10 * time.Second)
				for {
					var waiting int
					if err := db.Bun().NewRaw(
						"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND position(? in query) > 0",
						key,
					).Scan(ctx, &waiting); err != nil {
						t.Fatal(err)
					}
					if waiting > 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("the session write never waited for the competing transaction's row lock")
					}
					time.Sleep(20 * time.Millisecond)
				}
				if err := competing.Commit(); err != nil {
					t.Fatal(err)
				}
				return <-done
			}

			saveKey := fmt.Sprintf("save-%d", time.Now().UnixNano())
			if err := store.CreateSession(ctx, auth.StoredSession{Key: saveKey, Data: []byte("first"), ExpiresAt: future}); err != nil {
				t.Fatal(err)
			}
			err := busy(saveKey, func() error {
				return store.UpdateSession(ctx, auth.StoredSession{Key: saveKey, Data: []byte("second"), ExpiresAt: future})
			})
			if err != nil {
				t.Errorf("SaveSession of a row another request committed first failed (default_transaction_isolation=%q), want success: %v", level, err)
			}
			if got, err := store.StoredSession(ctx, saveKey); err != nil || string(got.Data) != "second" {
				t.Errorf("session after the busy save = %q err %v, want the later save (second) to win", got.Data, err)
			}

			deleteKey := fmt.Sprintf("delete-%d", time.Now().UnixNano())
			if err := store.CreateSession(ctx, auth.StoredSession{Key: deleteKey, Data: []byte("first"), ExpiresAt: future}); err != nil {
				t.Fatal(err)
			}
			err = busy(deleteKey, func() error { return store.DeleteSession(ctx, deleteKey) })
			if err != nil {
				t.Errorf("DeleteSession of a row another request committed first failed (default_transaction_isolation=%q), want success: %v", level, err)
			}
			if _, err := store.StoredSession(ctx, deleteKey); !errors.Is(err, auth.ErrSessionNotFound) {
				t.Errorf("session after the busy delete = %v, want ErrSessionNotFound", err)
			}
		})
	}
}

func TestSessionWritesInsideRunInTxTakeTheTransactionsIsolationAndRollBackWithIt(t *testing.T) {
	for _, level := range isolationLevels() {
		t.Run(isolationName(level), func(t *testing.T) {
			ctx := context.Background()
			db := isolationDB(t, level)
			store := auth.NewBunStore(db)
			future := time.Now().Add(time.Hour)
			past := time.Now().Add(-time.Hour)
			rollback := errors.New("roll it back")

			err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
				if err := tx.CreateSession(ctx, auth.StoredSession{Key: "inside", Data: []byte("x"), ExpiresAt: future}); err != nil {
					return err
				}
				if err := tx.CreateSession(ctx, auth.StoredSession{Key: "dead", Data: []byte("x"), ExpiresAt: past}); err != nil {
					return err
				}
				if deleted, err := tx.DeleteExpiredSessions(ctx, time.Now()); err != nil || deleted != 1 {
					t.Errorf("DeleteExpiredSessions inside the transaction = %d err %v, want 1", deleted, err)
				}
				if err := tx.DeleteSession(ctx, "inside-not-there"); !errors.Is(err, auth.ErrSessionNotFound) {
					t.Errorf("DeleteSession of a missing key inside the transaction = %v, want ErrSessionNotFound", err)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatalf("RunInTx = %v, want the callback's error", err)
			}
			if _, err := store.StoredSession(ctx, "inside"); !errors.Is(err, auth.ErrSessionNotFound) {
				t.Errorf("a session saved in a rolled-back transaction = %v, want ErrSessionNotFound", err)
			}
		})
	}
}

func TestRunInTxOfAStoreWithAHookIsReadCommittedUnderASerializableDefault(t *testing.T) {
	ctx := context.Background()
	db := isolationDB(t, "serializable")
	// The hook sees the isolation of the transaction it runs in, read from inside
	// it: nothing another connection of the shared server holds can change that.
	var seen []string
	hook := func(ctx context.Context, tx bun.IDB, _ *auth.User) error {
		var level string
		if err := tx.NewRaw("SHOW transaction_isolation").Scan(ctx, &level); err != nil {
			return err
		}
		seen = append(seen, level)
		return nil
	}
	store := auth.NewBunStore(db, auth.WithUserCreatedHook(hook))

	err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
		// A user created inside it runs the hook in a savepoint that inherits the
		// isolation of the transaction RunInTx opened (S3f).
		return tx.InsertUser(ctx, &auth.User{Username: "hooked"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "read committed" {
		t.Errorf("the hook of a user created inside RunInTx of a store with a hook ran at %q, want exactly one run at \"read committed\" (S3f) under a serializable default", seen)
	}
}
