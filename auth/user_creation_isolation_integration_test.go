//go:build integration

package auth_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// The user-creation transaction opens READ COMMITTED on PostgreSQL whatever the
// database's default_transaction_isolation is. A hook that reads before the
// user row is committed (the personal-organization hook reads the taken slugs)
// makes concurrent creations conflict under SERIALIZABLE (40001) and
// REPEATABLE READ, and nothing inside the transaction can retry that; opening
// it READ COMMITTED means concurrent creations succeed at any default.

func TestConcurrentUserCreationSucceedsWhateverTheDatabaseDefaultIsolation(t *testing.T) {
	for _, level := range []string{"", "repeatable read", "serializable"} {
		name := level
		if name == "" {
			name = "server default"
		}
		t.Run(name, func(t *testing.T) {
			// Replace the parameter, never append: a connection string that
			// already carries one (a run under a strict ambient default) would
			// otherwise keep its own and this subtest would not run at level.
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
			var got string
			if err := db.Bun().NewRaw("SHOW default_transaction_isolation").Scan(context.Background(), &got); err != nil {
				t.Fatal(err)
			}
			want := level
			if want == "" {
				want = "read committed"
			}
			if got != want {
				t.Fatalf("default_transaction_isolation = %q, want %q: the setting did not reach the database", got, want)
			}

			// The hook reads the table the transaction is about to write, as a
			// slug lookup does: the read-then-write that conflicts when two
			// transactions run at SERIALIZABLE.
			store := auth.NewBunStore(db, auth.WithUserCreatedHook(
				func(ctx context.Context, tx bun.IDB, user *auth.User) error {
					var existing int
					return tx.NewRaw("SELECT count(*) FROM auth_users WHERE username <> ?", user.Username).Scan(ctx, &existing)
				},
			))
			manager := auth.NewManager(store, auth.NewPasswordHasher())

			const creators = 40
			errs := make([]error, creators)
			var group sync.WaitGroup
			start := make(chan struct{})
			for i := 0; i < creators; i++ {
				group.Add(1)
				go func() {
					defer group.Done()
					<-start
					_, errs[i] = manager.CreateUser(context.Background(), auth.CreateUserOptions{Username: fmt.Sprintf("creator%d", i)})
				}()
			}
			close(start)
			group.Wait()
			failed := 0
			var first error
			for _, err := range errs {
				if err != nil {
					failed++
					if first == nil {
						first = err
					}
				}
			}
			if failed > 0 {
				t.Errorf("%d of %d concurrent user creations failed at default isolation %q, first: %v", failed, creators, level, first)
			}
			var users int
			if err := db.Bun().NewRaw("SELECT count(*) FROM auth_users").Scan(context.Background(), &users); err != nil {
				t.Fatal(err)
			}
			if users != creators-failed {
				t.Errorf("%d users stored, want %d", users, creators-failed)
			}
		})
	}
}
