//go:build sqlite_integration

package migrations_test

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/testdb"
)

// Source: management/project_commands.go prints "No migrations to apply." for an
// empty result, and Django's migrate does the same. A project whose apps own no
// migrations (custom user store) gets an error instead.
func TestApplyWithNoMigrationsIsANoOp(t *testing.T) {
	db := testdb.SQLite(t, seedSettings{})
	runner := testdb.Runner(t, db)
	if names, err := runner.Apply(context.Background()); err != nil || len(names) != 0 {
		t.Errorf("Apply() = %v, %v; want nothing to do", names, err)
	}
}

type seedSettings struct{}

func (seedSettings) Name() string { return "seed" }
func (seedSettings) MigrationFS() fs.FS {
	return fstest.MapFS{
		"20260901000000_seed.tx.up.sql":   {Data: []byte("SELECT 1;")},
		"20260901000000_seed.tx.down.sql": {Data: []byte("SELECT 1;")},
	}
}
