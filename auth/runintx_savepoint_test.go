package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/uptrace/bun"
)

func sessGroups(t *testing.T, db *database.DB) []string {
	t.Helper()
	var names []string
	if err := db.Bun().NewRaw("SELECT name FROM auth_groups ORDER BY name").Scan(context.Background(), &names); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestRunInTxInsideRunInTxIsASavepoint(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB, store *auth.BunStore) {
		// A second transaction on the pool would wait for the first one.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		abort := errors.New("abort")
		for _, test := range []struct {
			name         string
			inner, outer error
			want         []string
		}{
			{"the outer one fails", nil, abort, nil},
			{"the inner one fails", abort, nil, []string{"outer"}},
			{"both succeed", nil, nil, []string{"deepest", "inner", "outer"}},
		} {
			if _, err := db.Bun().ExecContext(ctx, "DELETE FROM auth_groups"); err != nil {
				t.Fatal(err)
			}
			err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
				if err := tx.CreateGroup(ctx, "outer"); err != nil {
					return err
				}
				got := tx.RunInTx(ctx, func(ctx context.Context, inner *auth.BunStore) error {
					if err := inner.CreateGroup(ctx, "inner"); err != nil {
						return err
					}
					if err := inner.RunInTx(ctx, func(ctx context.Context, deepest *auth.BunStore) error {
						return deepest.CreateGroup(ctx, "deepest")
					}); err != nil {
						return err
					}
					return test.inner
				})
				if !errors.Is(got, test.inner) {
					t.Errorf("%s: nested RunInTx = %v", test.name, got)
				}
				return test.outer
			})
			if !errors.Is(err, test.outer) {
				t.Errorf("%s: RunInTx = %v", test.name, err)
			}
			if got := sessGroups(t, db); len(got) != len(test.want) {
				t.Errorf("%s: groups = %v, want %v", test.name, got, test.want)
			}
		}
	})
}

func TestCreateUserThatFailsInsideRunInTxLeavesTheRestOfTheTransaction(t *testing.T) {
	refused := errors.New("refused")
	sessEachDatabase(t, func(t *testing.T, db *database.DB, _ *auth.BunStore) {
		for name, test := range map[string]struct {
			hook func(row context.CancelFunc) auth.UserCreatedHook
			// timeout is the deadline of the failing row, 0 for none.
			timeout bool
			want    error
		}{
			"the hook refuses": {
				hook: func(context.CancelFunc) auth.UserCreatedHook {
					return func(context.Context, bun.IDB, *auth.User) error { return refused }
				},
				want: refused,
			},
			"cancelled between two statements": {
				hook: func(cancel context.CancelFunc) auth.UserCreatedHook {
					return func(context.Context, bun.IDB, *auth.User) error { cancel(); return context.Canceled }
				},
				want: context.Canceled,
			},
			"cancelled before the first statement": {want: context.Canceled},
			"past its deadline":                    {timeout: true, want: context.DeadlineExceeded},
		} {
			t.Run(name, func(t *testing.T) {
				for _, table := range []string{"auth_users", "auth_groups"} {
					if _, err := db.Bun().ExecContext(context.Background(), "DELETE FROM "+table); err != nil {
						t.Fatal(err)
					}
				}
				var cancelRow context.CancelFunc
				failing := false
				var options []auth.StoreOption
				if test.hook != nil {
					options = append(options, auth.WithUserCreatedHook(func(ctx context.Context, tx bun.IDB, user *auth.User) error {
						if !failing {
							return nil
						}
						return test.hook(cancelRow)(ctx, tx, user)
					}))
				}
				store := auth.NewBunStore(db, options...)
				err := store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
					manager := auth.NewManager(tx, auth.NewPasswordHasher())
					if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "before"}); err != nil {
						return err
					}
					row, cancel := context.WithCancel(ctx)
					if test.timeout {
						row, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
					}
					defer cancel()
					cancelRow, failing = cancel, true
					if test.hook == nil {
						cancel()
					}
					user := &auth.User{Username: "failing", DateJoined: time.Now()}
					if err := tx.InsertUser(row, user); !errors.Is(err, test.want) {
						t.Errorf("InsertUser = %v, want %v", err, test.want)
					}
					failing = false
					_, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "after"})
					return err
				})
				if err != nil {
					t.Fatalf("RunInTx = %v, want the outer transaction to commit", err)
				}
				var names []string
				if err := db.Bun().NewRaw("SELECT username FROM auth_users ORDER BY username").Scan(context.Background(), &names); err != nil {
					t.Fatal(err)
				}
				if len(names) != 2 || names[0] != "after" || names[1] != "before" {
					t.Errorf("users = %v, want after and before", names)
				}
			})
		}
	})
}
