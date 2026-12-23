//go:build sqlite_integration

package migrations_test

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/migrations"
)

type issue56App struct {
	name  string
	files fstest.MapFS
}

func (app issue56App) Name() string       { return app.name }
func (app issue56App) MigrationFS() fs.FS { return app.files }

// Source: the confirmation value is "rollback-last-group" and
// docs/migrations.md calls Rollback destructive and explicit. When the last
// applied group is unknown to this build (older release, app removed from the
// registry) it must fail, not destroy the group before it.
func TestIssue56RollbackDoesNotReachPastTheLastAppliedGroup(t *testing.T) {
	knownbug.Expect(t, 56, "group 1 was dropped although group 2 is the last applied group")
	ctx := context.Background()
	accounts := issue56App{name: "accounts", files: fstest.MapFS{
		"20260901000001_accounts.tx.up.sql":   {Data: []byte("CREATE TABLE accounts (id integer); INSERT INTO accounts VALUES (1);")},
		"20260901000001_accounts.tx.down.sql": {Data: []byte("DROP TABLE accounts;")},
	}}
	billing := issue56App{name: "billing", files: fstest.MapFS{
		"20260901000002_billing.tx.up.sql":   {Data: []byte("CREATE TABLE billing (id integer);")},
		"20260901000002_billing.tx.down.sql": {Data: []byte("DROP TABLE billing;")},
	}}
	db := testdb.SQLite(t, accounts)         // group 1
	testdb.Migrate(t, db, accounts, billing) // group 2, from a newer release

	rolled, err := testdb.Runner(t, db, accounts).Rollback(ctx, migrations.ConfirmRollback)
	t.Logf("old release Rollback() = %v, %v", rolled, err)

	var rows int
	if scanErr := db.Bun().NewRaw("SELECT count(*) FROM accounts").Scan(ctx, &rows); scanErr != nil {
		t.Fatalf("group 1 was dropped although group 2 is the last applied group: %v", scanErr)
	}
}
