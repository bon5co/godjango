//go:build integration

package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

// Source: auth/session_store.go "Inside a transaction already open (a store from
// RunInTx) the write is a savepoint"; auth/bun_store.go InsertUser says the
// same. docs/auth-persistence.md calls RunInTx "the store-owned transaction
// boundary". A nested boundary must join the outer one, as Django's atomic does.
func TestIssue55NestedStoreRunInTxJoinsOuterTransaction(t *testing.T) {
	knownbug.Expect(t, 55, "written by the nested call stayed committed")
	for name, open := range map[string]func() *database.DB{
		"postgres": func() *database.DB { return testdb.Postgres(t, auth.App) },
		"sqlite":   func() *database.DB { return testdb.SQLite(t, auth.App) },
	} {
		t.Run(name, func(t *testing.T) {
			db := open()
			store := auth.NewBunStore(db)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			abort := errors.New("outer work failed")

			var nestedErr error
			err := store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
				nestedErr = tx.RunInTx(ctx, func(ctx context.Context, inner *auth.BunStore) error {
					return inner.CreateGroup(ctx, "editors")
				})
				return abort
			})
			t.Logf("nested RunInTx error = %v; outer error = %v", nestedErr, err)
			if nestedErr != nil {
				t.Errorf("nested RunInTx failed: %v", nestedErr)
			}

			var groups int
			if err := db.Bun().NewRaw("SELECT count(*) FROM auth_groups").Scan(context.Background(), &groups); err != nil {
				t.Fatal(err)
			}
			if groups != 0 {
				t.Errorf("outer transaction rolled back but %d group(s) written by the nested call stayed committed", groups)
			}
		})
	}
}
