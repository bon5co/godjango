//go:build sqlite_integration

package migrations_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// The SQLite side of TestPostgresFailedCommitIsReportedAndTheMigrationStaysPending:
// the deferred foreign key fails at COMMIT, after every statement succeeded.
func TestSQLiteFailedCommitIsReportedAndTheMigrationStaysPending(t *testing.T) {
	ctx := context.Background()
	db := testdb.SQLite(t, auth.App)
	runner := testdb.Runner(t, db, fixtureApp{name: "books", migrations: fstest.MapFS{
		"20260901000000_books.tx.up.sql": {Data: []byte(`
CREATE TABLE authors (id integer PRIMARY KEY);
CREATE TABLE books (author_id integer REFERENCES authors(id) DEFERRABLE INITIALLY DEFERRED);
INSERT INTO books VALUES (42);
`)},
		"20260901000000_books.tx.down.sql": {Data: []byte("DROP TABLE books; DROP TABLE authors;")},
	}})

	applied, err := runner.Apply(ctx)
	// The foreign key is deferred, so its violation can only come from COMMIT.
	if err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("Apply() = %v, %v, want the foreign key violation COMMIT reported", applied, err)
	}
	status, statusErr := runner.Status(ctx)
	if statusErr != nil {
		t.Fatal(statusErr)
	}
	if len(status) != 1 || status[0].Applied {
		t.Errorf("status = %+v, want the migration still pending", status)
	}
	var tables int
	if err := db.Bun().NewRaw("SELECT count(*) FROM sqlite_master WHERE name = 'books'").Scan(ctx, &tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Error("table books survived a failed COMMIT")
	}
}
