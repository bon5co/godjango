package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// The user-created hook seam (S9). The bodies run against SQLite here and
// against PostgreSQL in the integration-tagged file, so a rule that holds on
// one dialect and not the other is a failing test, not a surprise.

func TestUserCreatedHooksOnSQLite(t *testing.T) {
	runUserCreatedHookContract(t, func(t *testing.T) *database.DB {
		return testdb.SQLite(t, auth.App)
	})
}

func runUserCreatedHookContract(t *testing.T, open func(*testing.T) *database.DB) {
	t.Run("hook runs in the user's transaction after the row exists", func(t *testing.T) {
		db := open(t)
		prepareHookProbe(t, db)
		var sawUser bool
		store := auth.NewBunStore(db, auth.WithUserCreatedHook(
			func(ctx context.Context, tx bun.IDB, user *auth.User) error {
				if user.ID == "" {
					return errors.New("hook ran before the user had an id")
				}
				var count int
				if err := tx.NewRaw(
					"SELECT count(*) FROM auth_users WHERE id = ?", user.ID,
				).Scan(ctx, &count); err != nil {
					return err
				}
				sawUser = count == 1
				_, err := tx.NewRaw(
					"INSERT INTO hook_probe (user_id) VALUES (?)", user.ID,
				).Exec(ctx)
				return err
			},
		))
		user := createHookUser(t, store, "alice")
		if !sawUser {
			t.Fatal("the hook did not see the inserted user row through its transaction")
		}
		if got := countRows(t, db, "hook_probe", user.ID); got != 1 {
			t.Fatalf("hook rows = %d, want 1", got)
		}
		if got := countUsers(t, db, "alice"); got != 1 {
			t.Fatalf("users = %d, want 1", got)
		}
	})

	t.Run("hook error rolls the user and the hook's own writes back", func(t *testing.T) {
		db := open(t)
		prepareHookProbe(t, db)
		boom := errors.New("hook refused")
		store := auth.NewBunStore(db, auth.WithUserCreatedHook(
			func(ctx context.Context, tx bun.IDB, user *auth.User) error {
				if _, err := tx.NewRaw(
					"INSERT INTO hook_probe (user_id) VALUES (?)", user.ID,
				).Exec(ctx); err != nil {
					return err
				}
				return boom
			},
		))
		password := "correct horse"
		user, err := auth.NewManager(store, auth.NewPasswordHasher()).CreateUser(
			context.Background(),
			auth.CreateUserOptions{Username: "bob", Password: &password},
		)
		if !errors.Is(err, boom) {
			t.Fatalf("CreateUser error = %v, want the hook's error", err)
		}
		if user != nil {
			t.Fatalf("CreateUser returned a user alongside an error: %+v", user)
		}
		if got := countUsers(t, db, "bob"); got != 0 {
			t.Fatalf("users after failed hook = %d, want 0", got)
		}
		if got := countAll(t, db, "hook_probe"); got != 0 {
			t.Fatalf("hook rows after rollback = %d, want 0", got)
		}
	})

	t.Run("hooks run in registration order and the first error stops the rest", func(t *testing.T) {
		db := open(t)
		var order []string
		step := func(name string, err error) auth.UserCreatedHook {
			return func(context.Context, bun.IDB, *auth.User) error {
				order = append(order, name)
				return err
			}
		}
		store := auth.NewBunStore(db,
			auth.WithUserCreatedHook(step("first", nil)),
			auth.WithUserCreatedHook(nil),
			auth.WithUserCreatedHook(step("second", errors.New("stop"))),
			auth.WithUserCreatedHook(step("third", nil)),
		)
		password := "correct horse"
		_, err := auth.NewManager(store, auth.NewPasswordHasher()).CreateUser(
			context.Background(),
			auth.CreateUserOptions{Username: "carol", Password: &password},
		)
		if err == nil {
			t.Fatal("CreateUser succeeded although a hook failed")
		}
		if len(order) != 2 || order[0] != "first" || order[1] != "second" {
			t.Fatalf("hook order = %v, want [first second]", order)
		}
	})

	t.Run("a store inside RunInTx keeps the hooks and only the failed creation rolls back", func(t *testing.T) {
		db := open(t)
		boom := errors.New("no dave")
		store := auth.NewBunStore(db, auth.WithUserCreatedHook(
			func(_ context.Context, _ bun.IDB, user *auth.User) error {
				if user.Username == "dave" {
					return boom
				}
				return nil
			},
		))
		password := "correct horse"
		err := store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
			manager := auth.NewManager(tx, auth.NewPasswordHasher())
			if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "erin", Password: &password}); err != nil {
				return err
			}
			if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "dave", Password: &password}); !errors.Is(err, boom) {
				t.Errorf("CreateUser(dave) error = %v, want the hook's error", err)
			}
			// The outer transaction is still usable after the failed creation.
			_, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "frank", Password: &password})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		for username, want := range map[string]int{"erin": 1, "dave": 0, "frank": 1} {
			if got := countUsers(t, db, username); got != want {
				t.Errorf("users named %s = %d, want %d", username, got, want)
			}
		}
	})

	t.Run("a store without hooks inserts as before", func(t *testing.T) {
		db := open(t)
		user := createHookUser(t, auth.NewBunStore(db), "gina")
		if user.ID == "" {
			t.Fatal("user has no id")
		}
		if got := countUsers(t, db, "gina"); got != 1 {
			t.Fatalf("users = %d, want 1", got)
		}
	})
}

func prepareHookProbe(t *testing.T, db *database.DB) {
	t.Helper()
	if _, err := db.Bun().ExecContext(
		context.Background(),
		"CREATE TABLE hook_probe (user_id text NOT NULL)",
	); err != nil {
		t.Fatal(err)
	}
}

func createHookUser(t *testing.T, store *auth.BunStore, username string) *auth.User {
	t.Helper()
	password := "correct horse"
	user, err := auth.NewManager(store, auth.NewPasswordHasher()).CreateUser(
		context.Background(),
		auth.CreateUserOptions{Username: username, Password: &password},
	)
	if err != nil {
		t.Fatal(err)
	}
	return user
}

func countUsers(t *testing.T, db *database.DB, username string) int {
	t.Helper()
	var count int
	if err := db.Bun().NewRaw(
		"SELECT count(*) FROM auth_users WHERE username = ?", username,
	).Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}

func countRows(t *testing.T, db *database.DB, table, userID string) int {
	t.Helper()
	var count int
	if err := db.Bun().NewRaw(
		"SELECT count(*) FROM "+table+" WHERE user_id = ?", userID,
	).Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}

func countAll(t *testing.T, db *database.DB, table string) int {
	t.Helper()
	var count int
	if err := db.Bun().NewRaw("SELECT count(*) FROM "+table).Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}
