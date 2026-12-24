//go:build integration

package database_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

// intactSleepInterrupted runs a statement whose context ends once PostgreSQL is
// executing it.
func intactSleepInterrupted(t *testing.T, db *database.DB, tx bun.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	statement, interrupt := context.WithCancel(ctx)
	defer interrupt()
	watched := make(chan error, 1)
	go func() {
		defer interrupt()
		for {
			var sleeping int
			err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'").Scan(ctx, &sleeping)
			if err != nil || sleeping > 0 {
				watched <- err
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, err := tx.ExecContext(statement, "INSERT INTO a SELECT 2 FROM pg_sleep(600)")
	if watchErr := <-watched; watchErr != nil {
		t.Fatal(watchErr)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted statement = %v, want context.Canceled", err)
	}
}

// What SQLite does in a handle of this package is what PostgreSQL does: after an
// interrupted write nothing runs in the transaction and none of it is committed,
// in a savepoint or outside one.
func TestPostgresInterruptedWriteCommitsNothing(t *testing.T) {
	for _, savepoint := range []bool{false, true} {
		name := "in the transaction"
		if savepoint {
			name = "in a savepoint"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db := testdb.Postgres(t)
			dataExec(t, db, "CREATE TABLE a (x integer)")
			err := database.RunInTx(ctx, db, func(ctx context.Context, tx bun.Tx) error {
				if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (1)"); err != nil {
					return err
				}
				if savepoint {
					_ = tx.RunInTx(ctx, nil, func(_ context.Context, inner bun.Tx) error {
						intactSleepInterrupted(t, db, inner)
						return context.Canceled
					})
				} else {
					intactSleepInterrupted(t, db, tx)
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (3)"); err == nil {
					t.Error("a later statement ran")
				}
				return nil
			})
			if err == nil {
				t.Error("RunInTx committed")
			}
			if count := dataCount(t, db, "SELECT count(*) FROM a"); count != 0 {
				t.Errorf("rows = %d, want none", count)
			}
			dataExec(t, db, "INSERT INTO a VALUES (7)")
		})
	}
}
