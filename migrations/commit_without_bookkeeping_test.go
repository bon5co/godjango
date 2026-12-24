//go:build integration

package migrations_test

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/uptrace/bun"
)

type interruptedApp struct{ files fstest.MapFS }

func (interruptedApp) Name() string           { return "books" }
func (app interruptedApp) MigrationFS() fs.FS { return app.files }

// cancels the context the moment the migration's COMMIT has succeeded, which is
// what a deploy timeout or a killed process does at that point.
type cancelAfterCommit struct{ cancel context.CancelFunc }

func (hook cancelAfterCommit) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (hook cancelAfterCommit) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if event.Query == "COMMIT" {
		hook.cancel()
	}
}

// Source: docs/migrations.md promises transactional migrations; Django records
// an atomic migration inside its own transaction, so schema and record cannot
// disagree and a rerun always works.
func TestRerunAfterInterruptionAtCommitSucceeds(t *testing.T) {
	db := testdb.Postgres(t, auth.App)
	app := interruptedApp{files: fstest.MapFS{
		"20260901000000_books.tx.up.sql":   {Data: []byte("CREATE TABLE books (id int);")},
		"20260901000000_books.tx.down.sql": {Data: []byte("DROP TABLE books;")},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	db.Bun().AddQueryHook(cancelAfterCommit{cancel: cancel})
	_, first := testdb.Runner(t, db, app).Apply(ctx)
	t.Logf("interrupted Apply() = %v", first)

	for attempt := 1; attempt <= 2; attempt++ {
		if _, err := testdb.Runner(t, db, app).Apply(context.Background()); err != nil {
			t.Errorf("rerun %d: %v", attempt, err)
		}
	}
}
