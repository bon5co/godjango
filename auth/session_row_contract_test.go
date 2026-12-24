package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestSessionRowsAreCreatedOnceAndChangedOnlyWhileTheyExist(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		later := time.Now().Add(time.Hour).UTC().Truncate(time.Millisecond)
		session := auth.StoredSession{Key: "k", Data: []byte("one"), ExpiresAt: later}
		missing := func(step string) {
			t.Helper()
			for name, err := range map[string]error{
				"UpdateSession": store.UpdateSession(ctx, session),
				"ExtendSession": store.ExtendSession(ctx, session.Key, later),
				"DeleteSession": store.DeleteSession(ctx, session.Key),
			} {
				if !errors.Is(err, auth.ErrSessionNotFound) {
					t.Errorf("%s: %s = %v, want ErrSessionNotFound", step, name, err)
				}
			}
			if rows := sessCount(t, db, "auth_sessions"); rows != 0 {
				t.Errorf("%s: rows = %d", step, rows)
			}
		}
		stored := func(step, data string, expiresAt time.Time) {
			t.Helper()
			got, err := store.StoredSession(ctx, session.Key)
			if err != nil || string(got.Data) != data || !got.ExpiresAt.Equal(expiresAt) {
				t.Errorf("%s: stored = %q until %v (%v), want %q until %v", step, got.Data, got.ExpiresAt, err, data, expiresAt)
			}
		}

		missing("before it exists")
		for name, err := range map[string]error{
			"CreateSession": store.CreateSession(ctx, auth.StoredSession{Data: []byte("x"), ExpiresAt: later}),
			"UpdateSession": store.UpdateSession(ctx, auth.StoredSession{Data: []byte("x"), ExpiresAt: later}),
		} {
			if err == nil || err.Error() != "godjango auth: session key is required" {
				t.Errorf("%s without a key = %v", name, err)
			}
		}

		if err := store.CreateSession(ctx, session); err != nil {
			t.Fatal(err)
		}
		again := session
		again.Data = []byte("two")
		if err := store.CreateSession(ctx, again); err == nil {
			t.Error("CreateSession of a taken key succeeded")
		}
		stored("after a second create", "one", later)

		moved := later.Add(time.Hour)
		again.ExpiresAt = moved
		if err := store.UpdateSession(ctx, again); err != nil {
			t.Fatal(err)
		}
		stored("after an update", "two", moved)
		if err := store.ExtendSession(ctx, session.Key, later); err != nil {
			t.Fatal(err)
		}
		stored("after an extension", "two", later)

		if err := store.DeleteSession(ctx, session.Key); err != nil {
			t.Fatal(err)
		}
		missing("after it was deleted")

		// Inside a transaction a missing session does not spoil it.
		err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
			if err := tx.ExtendSession(ctx, "gone", later); !errors.Is(err, auth.ErrSessionNotFound) {
				t.Errorf("ExtendSession in a transaction = %v", err)
			}
			return tx.CreateSession(ctx, session)
		})
		if err != nil {
			t.Fatal(err)
		}
		stored("after the transaction", "one", later)

		ended, cancel := context.WithCancel(ctx)
		cancel()
		if err := store.UpdateSession(ended, again); !errors.Is(err, context.Canceled) {
			t.Errorf("UpdateSession under an ended context = %v", err)
		}
		stored("after a cancelled update", "one", later)
	})
}
