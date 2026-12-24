package migrations_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/uptrace/bun"
)

const dataSchema = `
CREATE TABLE authors (id integer PRIMARY KEY);
CREATE TABLE editors (id integer PRIMARY KEY);
CREATE TABLE books (
	id integer PRIMARY KEY,
	author_id integer REFERENCES authors(id) ON DELETE CASCADE,
	editor_id integer REFERENCES authors(id) ON DELETE SET NULL
);
INSERT INTO authors VALUES (1), (2);
INSERT INTO books VALUES (1, 1, 2);
`

const dataRebuildBooks = `
CREATE TABLE new_books (
	id integer PRIMARY KEY,
	note text,
	editor_id integer REFERENCES authors(id),
	author_id integer REFERENCES authors(id)
);
INSERT INTO new_books (id, author_id, editor_id) SELECT id, author_id, editor_id FROM books;
DROP TABLE books;
ALTER TABLE new_books RENAME TO books;
`

// dataStep applies up as the second migration of a database that has
// dataSchema, after prepare has run outside any migration with the keys off.
func dataStep(t *testing.T, prepare, up, down string) (*database.DB, *migrations.Runner, error) {
	t.Helper()
	ctx := context.Background()
	db := dataSQLite(t)
	if _, err := dataRunner(t, db, dataMigrations(dataFirst, dataSchema, "SELECT 1;")).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if prepare != "" {
		for _, statement := range []string{"PRAGMA foreign_keys = OFF", prepare, "PRAGMA foreign_keys = ON"} {
			if _, err := db.Bun().ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	runner := dataRunner(t, db, dataMigrations(dataFirst, dataSchema, "SELECT 1;", dataSecond, up, down))
	_, err := runner.Apply(ctx)
	return db, runner, err
}

func dataInt(t *testing.T, db *database.DB, query string) int {
	t.Helper()
	var value int
	if err := db.Bun().QueryRowContext(context.Background(), query).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func TestSQLiteMigrationThatBreaksAForeignKeyIsRefused(t *testing.T) {
	const orphan = "INSERT INTO books VALUES (9, 7, NULL);"
	for _, test := range []struct{ name, prepare, up string }{
		{name: "parent rows deleted, no cascade", up: "DELETE FROM authors WHERE id = 1;"},
		{name: "parent rows deleted, no set null", up: "DELETE FROM authors WHERE id = 2;"},
		{name: "parent table dropped", up: "DROP TABLE authors;"},
		{name: "orphan inserted", up: orphan},
		{name: "one more than there were", prepare: orphan, up: "INSERT INTO books VALUES (10, 8, NULL);"},
		{
			name:    "moved from one key to another",
			prepare: orphan,
			up:      "UPDATE books SET author_id = 1, editor_id = 7 WHERE id = 9;",
		},
		{name: "a rebuild that adds one", prepare: orphan, up: dataRebuildBooks + "INSERT INTO books (id, author_id) VALUES (10, 8);"},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, runner, err := dataStep(t, test.prepare, "CREATE TABLE data_second (id int);"+test.up, "SELECT 1;")
			if err == nil {
				t.Fatal("Apply succeeded")
			}
			for _, part := range []string{dataSecond, "FOREIGN KEY constraint failed", `"books"`, `"authors"`} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("Apply = %v, want it to name %s", err, part)
				}
			}
			if got := dataApplied(t, runner); len(got) != 1 {
				t.Errorf("recorded = %v", got)
			}
			if dataExists(db, "data_second") {
				t.Error("the migration was not rolled back")
			}
			want := 1
			if test.prepare != "" {
				want = 2
			}
			if got := dataInt(t, db, "SELECT count(*) FROM books"); got != want {
				t.Errorf("books = %d, want %d", got, want)
			}
		})
	}
}

func TestSQLiteForeignKeyViolationsThatWereThereAreLeftAlone(t *testing.T) {
	const orphan = "INSERT INTO books VALUES (9, 7, NULL);"
	for _, test := range []struct{ name, prepare, up string }{
		{"an unrelated migration", orphan, "CREATE TABLE data_second (id int);"},
		{"a rebuild that renumbers the keys", orphan, dataRebuildBooks},
		{"one mended and one added on the same key", orphan, "UPDATE books SET author_id = 1 WHERE id = 9; INSERT INTO books VALUES (10, 8, NULL);"},
		{"children deleted before the parent", "", "DELETE FROM books; DELETE FROM authors;"},
		{"a table that points at one made later", "", "CREATE TABLE early (id integer REFERENCES later(id)); CREATE TABLE later (id integer PRIMARY KEY);"},
		{
			// SQLite cannot check a key on a column that is not unique.
			"a key that cannot be checked",
			"CREATE TABLE loose (name text); CREATE TABLE uses (name text REFERENCES loose(name))",
			"CREATE TABLE data_second (id int);",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The rows that start out broken are also a proof that the keys are
			// off while a migration runs: it writes what they would refuse.
			up := "CREATE TABLE data_keys AS SELECT foreign_keys FROM pragma_foreign_keys;" + test.up
			db, runner, err := dataStep(t, test.prepare, up, "SELECT 1;")
			if err != nil {
				t.Fatalf("Apply = %v", err)
			}
			if got := dataApplied(t, runner); len(got) != 2 {
				t.Errorf("recorded = %v", got)
			}
			if got := dataInt(t, db, "SELECT foreign_keys FROM data_keys"); got != 0 {
				t.Errorf("foreign_keys during the migration = %d", got)
			}
			if got := dataInt(t, db, "PRAGMA foreign_keys"); got != 1 {
				t.Errorf("foreign_keys after the migration = %d", got)
			}
		})
	}
}

func TestSQLiteMigrationThatMakesAKeyUncheckableIsRefused(t *testing.T) {
	_, runner, err := dataStep(t, "",
		"CREATE TABLE loose (name text); CREATE TABLE uses (name text REFERENCES loose(name));", "SELECT 1;")
	if err == nil || !strings.Contains(err.Error(), "foreign key mismatch") || !strings.Contains(err.Error(), `"uses"`) {
		t.Fatalf("Apply = %v", err)
	}
	if got := dataApplied(t, runner); len(got) != 1 {
		t.Errorf("recorded = %v", got)
	}
}

func TestSQLiteRollbackThatBreaksAForeignKeyIsRefused(t *testing.T) {
	ctx := context.Background()
	db, runner, err := dataStep(t, "", "CREATE TABLE data_second (id int);",
		"DROP TABLE data_second; DELETE FROM authors;")
	if err != nil {
		t.Fatal(err)
	}
	names, err := runner.Rollback(ctx, migrations.ConfirmRollback)
	if err == nil || len(names) != 0 || !strings.Contains(err.Error(), `"authors"`) {
		t.Fatalf("Rollback = %v, %v", names, err)
	}
	if !dataExists(db, "data_second") || dataInt(t, db, "SELECT count(*) FROM authors") != 2 {
		t.Error("the down migration was not rolled back")
	}
	if got := dataInt(t, db, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d", got)
	}
}

// dataKeys records what foreign_keys is at the moment a statement with text runs.
type dataKeys struct {
	text string
	db   *database.DB
	seen bool
}

func (hook *dataKeys) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if strings.Contains(event.Query, hook.text) {
		hook.seen = true
	}
	return ctx
}

func (*dataKeys) AfterQuery(context.Context, *bun.QueryEvent) {}

func TestSQLiteForeignKeysAreOnAgainAfterAFailureAndACancellation(t *testing.T) {
	for _, test := range []struct {
		name, up string
		stop     string
	}{
		{name: "failure", up: "SELECT * FROM data_missing;"},
		{name: "cancelled at a statement", up: "CREATE TABLE data_second (id int);", stop: "CREATE TABLE data_second"},
		{name: "cancelled at the record", up: "SELECT 1;", stop: "INSERT INTO godjango_migrations"},
	} {
		for _, address := range []string{"sqlite::memory:", "file"} {
			t.Run(test.name+" "+address, func(t *testing.T) {
				address := address
				if address == "file" {
					address = "sqlite:" + filepath.Join(t.TempDir(), "app.sqlite")
				}
				db, err := database.Open(context.Background(), database.DefaultSQLiteConfig(address))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := dataRunner(t, db, dataMigrations(dataFirst, dataSchema, "SELECT 1;")).Apply(context.Background()); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if test.stop != "" {
					db.Bun().AddQueryHook(&dataStopAt{text: test.stop, cancel: cancel})
				}
				off := &dataKeys{text: "PRAGMA foreign_keys = OFF"}
				db.Bun().AddQueryHook(off)
				files := dataMigrations(dataFirst, dataSchema, "SELECT 1;", dataSecond, test.up, "SELECT 1;")
				if _, err := dataRunner(t, db, files).Apply(ctx); err == nil {
					t.Fatal("Apply succeeded")
				}
				if !off.seen {
					t.Error("the keys were never switched off")
				}
				// An in-memory database is gone if the connection was replaced.
				if got := dataInt(t, db, "PRAGMA foreign_keys"); got != 1 {
					t.Errorf("foreign_keys = %d", got)
				}
				if got := dataInt(t, db, "SELECT count(*) FROM books"); got != 1 {
					t.Errorf("books = %d", got)
				}
			})
		}
	}
}

func TestSQLiteConnectionThatKeepsForeignKeysOffIsDiscarded(t *testing.T) {
	ctx := context.Background()
	db := dataSQLite(t)
	// A connection setting that only this connection has.
	if _, err := db.Bun().ExecContext(ctx, "PRAGMA cache_size = 1234"); err != nil {
		t.Fatal(err)
	}
	_, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := &dataStopAt{text: "PRAGMA foreign_keys = ON", cancel: cancel}
	db.Bun().AddQueryHook(stop)
	if names, err := dataRunner(t, db, dataTwo()).Apply(ctx); err != nil || len(names) != 2 {
		t.Fatalf("Apply = %v, %v", names, err)
	}
	if !stop.hit {
		t.Fatal("the keys were never switched back on")
	}
	if got := dataInt(t, db, "PRAGMA foreign_keys"); got != 1 {
		t.Errorf("foreign_keys = %d", got)
	}
}
