//go:build sqlite_integration

package migrations_test

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

// Source: https://sqlite.org/lang_altertable.html ("Making Other Kinds Of Table
// Schema Changes") step 1 is PRAGMA foreign_keys=OFF; Django's SQLite schema
// editor does the same around every rebuild. Invariant: a schema change must
// not delete rows. Every godjango migration runs inside a transaction, where
// that PRAGMA is silently ignored, so DROP TABLE on the parent cascades.
func TestIssue49SQLiteTableRebuildKeepsChildRows(t *testing.T) {
	knownbug.Expect(t, 49, "left 0 of 3 child rows")
	ctx := context.Background()
	first := issue49App{files: fstest.MapFS{
		"20260901000001_books.tx.up.sql": {Data: []byte(`
CREATE TABLE authors (id integer PRIMARY KEY, name text NOT NULL);
CREATE TABLE books (id integer PRIMARY KEY, author_id integer NOT NULL REFERENCES authors(id) ON DELETE CASCADE);
INSERT INTO authors VALUES (1, 'a');
INSERT INTO books VALUES (1, 1), (2, 1), (3, 1);
`)},
		"20260901000001_books.tx.down.sql": {Data: []byte("DROP TABLE books; DROP TABLE authors;")},
	}}
	db := testdb.SQLite(t, first)

	second := issue49App{files: fstest.MapFS{
		"20260901000001_books.tx.up.sql":   first.files["20260901000001_books.tx.up.sql"],
		"20260901000001_books.tx.down.sql": first.files["20260901000001_books.tx.down.sql"],
		"20260901000002_nullable_name.sqlite.up.sql": {Data: []byte(`
PRAGMA foreign_keys=OFF;
CREATE TABLE new_authors (id integer PRIMARY KEY, name text);
INSERT INTO new_authors SELECT id, name FROM authors;
DROP TABLE authors;
ALTER TABLE new_authors RENAME TO authors;
PRAGMA foreign_keys=ON;
`)},
		"20260901000002_nullable_name.sqlite.down.sql": {Data: []byte("SELECT 1;")},
	}}
	if _, err := testdb.Runner(t, db, second).Apply(ctx); err != nil {
		t.Fatalf("Apply() = %v", err)
	}
	var books int
	if err := db.Bun().NewRaw("SELECT count(*) FROM books").Scan(ctx, &books); err != nil {
		t.Fatal(err)
	}
	if books != 3 {
		t.Errorf("Apply() succeeded and left %d of 3 child rows", books)
	}
}

type issue49App struct{ files fstest.MapFS }

func (issue49App) Name() string           { return "books" }
func (app issue49App) MigrationFS() fs.FS { return app.files }
