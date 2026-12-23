package auth_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

type hookContextKey struct{}

// The hook gets the context of the call that creates the user, also when that
// call is made on the store RunInTx hands out: request values and the deadline
// belong to the call, not to the transaction around it.
func TestUserCreatedHookGetsTheContextOfTheCreatingCall(t *testing.T) {
	var seen []any
	store := auth.NewBunStore(testdb.SQLite(t, auth.App), auth.WithUserCreatedHook(
		func(ctx context.Context, _ bun.IDB, _ *auth.User) error {
			seen = append(seen, ctx.Value(hookContextKey{}))
			return nil
		},
	))
	err := store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
		call := context.WithValue(ctx, hookContextKey{}, "request-42")
		_, err := auth.NewManager(tx, auth.NewPasswordHasher()).CreateUser(call, auth.CreateUserOptions{Username: "ann"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0] != "request-42" {
		t.Errorf("the hook saw %v in its context, want [request-42]", seen)
	}
}
