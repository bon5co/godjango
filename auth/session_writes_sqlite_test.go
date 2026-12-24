package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// The session writes of auth.BunStore (save, delete, sweep) run as the single
// statements they are on SQLite: one statement is atomic there and takes no
// options. These tests pin their results on SQLite; the PostgreSQL isolation of
// the same writes is in session_writes_isolation_integration_test.go.

func TestSessionWritesOnSQLite(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(testdb.SQLite(t, auth.App))
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)

	if err := store.CreateSession(ctx, auth.StoredSession{Key: "", Data: []byte("x"), ExpiresAt: future}); err == nil ||
		err.Error() != "godjango auth: session key is required" {
		t.Fatalf("save with an empty key = %v, want %q", err, "godjango auth: session key is required")
	}
	if err := store.CreateSession(ctx, auth.StoredSession{Key: "k", Data: []byte("one"), ExpiresAt: future}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSession(ctx, auth.StoredSession{Key: "k", Data: []byte("two"), ExpiresAt: future}); err != nil {
		t.Fatalf("saving the same key twice must update it: %v", err)
	}
	got, err := store.StoredSession(ctx, "k")
	if err != nil || string(got.Data) != "two" {
		t.Fatalf("stored session after the update = %q err %v, want two", got.Data, err)
	}

	if err := store.CreateSession(ctx, auth.StoredSession{Key: "dead-1", Data: []byte("x"), ExpiresAt: past}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(ctx, auth.StoredSession{Key: "dead-2", Data: []byte("x"), ExpiresAt: past}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.DeleteExpiredSessions(ctx, time.Now())
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteExpiredSessions = %d err %v, want the 2 expired sessions", deleted, err)
	}
	if deleted, err := store.DeleteExpiredSessions(ctx, time.Now()); err != nil || deleted != 0 {
		t.Fatalf("second DeleteExpiredSessions = %d err %v, want 0 and no error", deleted, err)
	}
	if _, err := store.StoredSession(ctx, "dead-1"); !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatalf("an expired session after the sweep = %v, want ErrSessionNotFound", err)
	}
	if _, err := store.StoredSession(ctx, "k"); err != nil {
		t.Fatalf("the live session after the sweep: %v", err)
	}

	if err := store.DeleteSession(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSession(ctx, "k"); !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatalf("deleting a session that is already gone: %v", err)
	}
	if _, err := store.StoredSession(ctx, "k"); !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatalf("a deleted session = %v, want ErrSessionNotFound", err)
	}
}

func TestSessionWritesInsideRunInTxFollowTheTransactionOnSQLite(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(testdb.SQLite(t, auth.App))
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	rollback := errors.New("roll it back")

	err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
		if err := tx.CreateSession(ctx, auth.StoredSession{Key: "gone", Data: []byte("x"), ExpiresAt: future}); err != nil {
			return err
		}
		if err := tx.CreateSession(ctx, auth.StoredSession{Key: "dead", Data: []byte("x"), ExpiresAt: past}); err != nil {
			return err
		}
		if deleted, err := tx.DeleteExpiredSessions(ctx, time.Now()); err != nil || deleted != 1 {
			t.Errorf("DeleteExpiredSessions inside the transaction = %d err %v, want 1", deleted, err)
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("RunInTx = %v, want the callback's error", err)
	}
	if _, err := store.StoredSession(ctx, "gone"); !errors.Is(err, auth.ErrSessionNotFound) {
		t.Fatalf("a session saved in a rolled-back transaction = %v, want ErrSessionNotFound", err)
	}

	err = store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
		if err := tx.CreateSession(ctx, auth.StoredSession{Key: "kept", Data: []byte("x"), ExpiresAt: future}); err != nil {
			return err
		}
		if err := tx.DeleteSession(ctx, "kept-not-there"); !errors.Is(err, auth.ErrSessionNotFound) {
			t.Errorf("DeleteSession of a missing key inside the transaction = %v, want ErrSessionNotFound", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StoredSession(ctx, "kept"); err != nil {
		t.Fatalf("a session saved in a committed transaction: %v", err)
	}
}
