//go:build integration

package migrations_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// A deferred constraint is checked at COMMIT, so here every statement succeeds
// and the COMMIT is what fails. Bun before v1.3.0 dropped that error, and the
// migration was recorded as applied although PostgreSQL had rolled it back.
func TestPostgresFailedCommitIsReportedAndTheMigrationStaysPending(t *testing.T) {
	ctx := context.Background()
	db := testdb.Postgres(t, auth.App)
	runner := testdb.Runner(t, db, fixtureApp{name: "books", migrations: fstest.MapFS{
		"20260901000000_books.tx.up.sql": {Data: []byte(`
CREATE TABLE authors (id int PRIMARY KEY);
CREATE TABLE books (author_id int REFERENCES authors(id) DEFERRABLE INITIALLY DEFERRED);
INSERT INTO books VALUES (42);
`)},
		"20260901000000_books.tx.down.sql": {Data: []byte("DROP TABLE books; DROP TABLE authors;")},
	}})

	applied, err := runner.Apply(ctx)
	if err == nil {
		t.Errorf("Apply() = %v and no error although COMMIT failed", applied)
	}
	status, statusErr := runner.Status(ctx)
	if statusErr != nil {
		t.Fatal(statusErr)
	}
	if len(status) != 1 || status[0].Applied {
		t.Errorf("status = %+v, want the migration still pending", status)
	}
	var exists bool
	if err := db.Bun().NewRaw("SELECT to_regclass('books') IS NOT NULL").Scan(ctx, &exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("table books survived a failed COMMIT")
	}
}
