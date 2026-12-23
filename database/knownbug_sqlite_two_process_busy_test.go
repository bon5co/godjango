package database_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/uptrace/bun"
)

// Two handles stand for the server and a management command on one file.
// Source: database.go sets busy_timeout(5000), so a writer is meant to wait for
// the other one, not fail. A deferred transaction that reads and then writes
// gets SQLITE_BUSY_SNAPSHOT immediately, which no busy timeout covers.
func TestIssue74SQLiteConcurrentProcessWritesWaitInsteadOfFailing(t *testing.T) {
	knownbug.Expect(t, 74, "transaction that read then wrote: database is locked")
	ctx := context.Background()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "app.sqlite")
	open := func() *database.DB {
		db, err := database.Open(ctx, database.DefaultSQLiteConfig(dsn))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	server, command := open(), open()
	if _, err := server.Bun().ExecContext(ctx, "CREATE TABLE notes (id integer)"); err != nil {
		t.Fatal(err)
	}
	other := make(chan error, 1)
	err := database.RunInTx(ctx, server, func(ctx context.Context, tx bun.Tx) error {
		var count int
		if err := tx.NewRaw("SELECT count(*) FROM notes").Scan(ctx, &count); err != nil {
			return err
		}
		go func() {
			_, err := command.Bun().ExecContext(context.Background(), "INSERT INTO notes VALUES (1)")
			other <- err
		}()
		time.Sleep(300 * time.Millisecond)
		_, err := tx.ExecContext(ctx, "INSERT INTO notes VALUES (2)")
		return err
	})
	if err != nil {
		t.Errorf("transaction that read then wrote: %v", err)
	}
	if err := <-other; err != nil {
		t.Errorf("the other writer: %v", err)
	}
}
