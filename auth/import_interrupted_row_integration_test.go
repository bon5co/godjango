//go:build integration

package auth_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// The same import on PostgreSQL, which loses the connection of an interrupted
// statement and the transaction with it.
func TestImportWithAnInterruptedRowCommitsNothingOnPostgres(t *testing.T) {
	db := testdb.Postgres(t, auth.App)
	intactImportLosesTheWholeTransaction(t, db, func(ctx context.Context, tx bun.IDB, cancelRow context.CancelFunc) error {
		go func() {
			sessWaitFor(t, func(ctx context.Context) (int, error) {
				var count int
				err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'").Scan(ctx, &count)
				return count, err
			})
			cancelRow()
		}()
		_, err := tx.ExecContext(ctx, "INSERT INTO auth_groups (name) SELECT 'slow' FROM pg_sleep(600)")
		return err
	})
}
