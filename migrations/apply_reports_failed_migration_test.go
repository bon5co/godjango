//go:build sqlite_integration

package migrations_test

import (
	"context"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/testdb"
)

type secondFailsApp struct{ files fstest.MapFS }

func (secondFailsApp) Name() string           { return "books" }
func (app secondFailsApp) MigrationFS() fs.FS { return app.files }

// Source: docs/migrations.md reads the result as `applied, err :=
// runner.Apply(ctx)` and says a failed migration "remains pending".
func TestApplyDoesNotListTheFailedMigration(t *testing.T) {
	db := testdb.SQLite(t, secondFailsApp{files: fstest.MapFS{
		"20260801000000_seed.tx.up.sql":   {Data: []byte("SELECT 1;")},
		"20260801000000_seed.tx.down.sql": {Data: []byte("SELECT 1;")},
	}})
	runner := testdb.Runner(t, db, secondFailsApp{files: fstest.MapFS{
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
