//go:build sqlite_integration

package migrations_test

import (
	"context"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

type issue81App struct{ files fstest.MapFS }

func (issue81App) Name() string           { return "books" }
func (app issue81App) MigrationFS() fs.FS { return app.files }

// Source: docs/migrations.md reads the result as `applied, err :=
// runner.Apply(ctx)` and says a failed migration "remains pending".
func TestIssue81ApplyDoesNotListTheFailedMigration(t *testing.T) {
	knownbug.Expect(t, 81, "failed and is pending")
	db := testdb.SQLite(t, issue81App{files: fstest.MapFS{
		"20260801000000_seed.tx.up.sql":   {Data: []byte("SELECT 1;")},
		"20260801000000_seed.tx.down.sql": {Data: []byte("SELECT 1;")},
	}})
	runner := testdb.Runner(t, db, issue81App{files: fstest.MapFS{
		"20260901000001_good.tx.up.sql":   {Data: []byte("CREATE TABLE good (id int);")},
		"20260901000001_good.tx.down.sql": {Data: []byte("DROP TABLE good;")},
		"20260901000002_bad.tx.up.sql":    {Data: []byte("SELECT * FROM missing;")},
		"20260901000002_bad.tx.down.sql":  {Data: []byte("SELECT 1;")},
	}})
	applied, err := runner.Apply(context.Background())
	if err == nil {
		t.Fatal("Apply() succeeded")
	}
	if slices.Contains(applied, "20260901000002_bad") {
		t.Errorf("Apply() applied = %v, but 20260901000002_bad failed and is pending", applied)
	}
}
