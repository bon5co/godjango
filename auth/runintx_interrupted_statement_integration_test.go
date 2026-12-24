//go:build integration

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// A creation whose context ends between two statements is undone, and the outer
// transaction goes on. PostgreSQL loses the connection of an interrupted
// statement, and with it the outer transaction: nothing of it may be committed.
func TestCreateUserCancelledInsideRunInTxOnPostgres(t *testing.T) {
	db := testdb.Postgres(t, auth.App)
	between, cancelBetween := context.WithCancel(context.Background())
	defer cancelBetween()
	cancelling := auth.NewBunStore(db, auth.WithUserCreatedHook(func(ctx context.Context, _ bun.IDB, user *auth.User) error {
		if user.Username != "cancelled" {
			return nil
		}
		cancelBetween()
		return ctx.Err()
	}))
	if err := cancelling.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
		if err := tx.InsertUser(between, &auth.User{Username: "cancelled", DateJoined: time.Now()}); err == nil {
			t.Error("a cancelled InsertUser succeeded")
		}
		return tx.InsertUser(ctx, &auth.User{Username: "kept", DateJoined: time.Now()})
	}); err != nil {
		t.Fatalf("RunInTx after a cancellation between statements = %v", err)
	}
	if users := sessCount(t, db, "auth_users"); users != 1 {
		t.Errorf("users = %d, want only the one created afterwards", users)
	}
	if _, err := db.Bun().ExecContext(context.Background(), "DELETE FROM auth_users"); err != nil {
		t.Fatal(err)
	}

	row, interrupt := context.WithCancel(context.Background())
	defer interrupt()
	sleeping := false
	store := auth.NewBunStore(db, auth.WithUserCreatedHook(func(ctx context.Context, tx bun.IDB, _ *auth.User) error {
		if !sleeping {
			return nil
		}
		_, err := tx.NewRaw("SELECT pg_sleep(60)").Exec(ctx)
		return err
	}))
	go func() {
		sessWaitFor(t, func(ctx context.Context) (int, error) {
			var count int
			err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'").Scan(ctx, &count)
			return count, err
		})
		interrupt()
	}()
	err := store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
		manager := auth.NewManager(tx, auth.NewPasswordHasher())
		if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "before"}); err != nil {
			return err
		}
		sleeping = true
		if err := tx.InsertUser(row, &auth.User{Username: "failing", DateJoined: time.Now()}); err == nil {
			t.Error("an interrupted InsertUser succeeded")
		}
		sleeping = false
		if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "after"}); err == nil {
			t.Error("a statement after the interruption succeeded")
		}
		return nil
	})
	if err == nil {
		t.Error("the outer transaction committed")
	}
	if users := sessCount(t, db, "auth_users"); users != 0 {
		t.Errorf("users = %d, want none", users)
	}
}
