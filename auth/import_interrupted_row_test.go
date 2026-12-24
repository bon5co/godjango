package auth_test

import (
	"context"
	"database/sql/driver"
	"slices"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
	"modernc.org/sqlite"
)

// intactCancel is what the SQL function intact_cancel calls. The function runs
// on the goroutine of the statement, so a context ends while SQLite is inside
// the statement, whatever the speed of the machine.
var intactCancel context.CancelFunc

func init() {
	sqlite.MustRegisterScalarFunction("intact_cancel", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		intactCancel()
		return int64(0), nil
	})
}

// intactImport creates users in one transaction, each under a context of its
// own, and skips a row that fails. The hook of the user "slow" makes a long
// insert, during which the context of that row ends.
func intactImport(
	t *testing.T,
	db *database.DB,
	slowInsert func(ctx context.Context, tx bun.IDB, cancelRow context.CancelFunc) error,
	names ...string,
) (skipped []string, err error) {
	t.Helper()
	var cancelRow context.CancelFunc
	store := auth.NewBunStore(db, auth.WithUserCreatedHook(func(ctx context.Context, tx bun.IDB, user *auth.User) error {
		if user.Username != "slow" {
			return nil
		}
		return slowInsert(ctx, tx, cancelRow)
	}))
	err = store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
		manager := auth.NewManager(tx, auth.NewPasswordHasher())
		for _, name := range names {
			row, cancel := context.WithCancel(ctx)
			cancelRow = cancel
			if _, err := manager.CreateUser(row, auth.CreateUserOptions{Username: name}); err != nil {
				skipped = append(skipped, name)
			}
			cancel()
		}
		return nil
	})
	return skipped, err
}

// intactImportLosesTheWholeTransaction checks what an import does when a write
// of one row is interrupted: the database has given up the transaction, so the
// rows after it fail too and none is committed.
func intactImportLosesTheWholeTransaction(
	t *testing.T,
	db *database.DB,
	slowInsert func(context.Context, bun.IDB, context.CancelFunc) error,
) {
	t.Helper()
	skipped, err := intactImport(t, db, slowInsert, "before", "slow", "after")
	if err == nil {
		t.Error("the import committed")
	}
	if !slices.Equal(skipped, []string{"slow", "after"}) {
		t.Errorf("skipped rows = %v, want the interrupted one and every later one", skipped)
	}
	if users := sessCount(t, db, "auth_users"); users != 0 {
		t.Errorf("users = %d, want none", users)
	}
	// The connection serves the next import.
	skipped, err = intactImport(t, db, slowInsert, "before", "after")
	if err != nil || len(skipped) != 0 {
		t.Fatalf("the next import: %v, skipped %v", err, skipped)
	}
	if users := sessCount(t, db, "auth_users"); users != 2 {
		t.Errorf("users = %d, want 2", users)
	}
}

func TestImportWithAnInterruptedRowCommitsNothingOnSQLite(t *testing.T) {
	db := testdb.SQLite(t, auth.App)
	intactImportLosesTheWholeTransaction(t, db, func(ctx context.Context, tx bun.IDB, cancelRow context.CancelFunc) error {
		intactCancel = cancelRow
		// The recursion has no end, so only the interruption ends the insert.
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_groups (id, name)
			WITH RECURSIVE c(x) AS (SELECT intact_cancel() UNION ALL SELECT x+1 FROM c)
			SELECT 'slow', count(*) FROM c`)
		return err
	})
}
