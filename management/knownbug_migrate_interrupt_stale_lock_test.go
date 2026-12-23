//go:build integration && unix

package management_test

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type issue60Settings struct{}

func (issue60Settings) Validate() error { return nil }

type issue60App struct{ sleep string }

func (issue60App) Name() string { return "books" }
func (app issue60App) MigrationFS() fs.FS {
	return fstest.MapFS{
		"20260901000000_books.tx.up.sql":   {Data: []byte("SELECT pg_sleep(" + app.sleep + ");")},
		"20260901000000_books.tx.down.sql": {Data: []byte("SELECT 1;")},
	}
}

// The child is the generated cmd/manage/main.go verbatim in what matters:
// ExecuteProject(context.Background(), ...), no signal handling.
func issue60Manage(dsn string) {
	configured, err := project.New(issue60Settings{}, issue60App{sleep: "3"})
	if err != nil {
		os.Exit(90)
	}
	os.Exit(management.ExecuteProject(context.Background(), []string{"migrate"}, management.ProjectOptions{
		Project: configured,
		Services: management.ProjectServices{
			Migrations: func(ctx context.Context) (management.MigrationManager, func() error, error) {
				db, err := database.Open(ctx, database.DefaultConfig(dsn))
				if err != nil {
					return nil, nil, err
				}
				catalog, err := migrations.CollectForDialect(configured, db.Dialect())
				if err != nil {
					return nil, nil, err
				}
				runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
				return runner, db.Close, err
			},
		},
	}, management.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}))
}

// Source: docs/migrations.md "The runner releases its lock with a fresh bounded
// context even when the migration context is canceled", and Django's migrate
// can simply be rerun after Ctrl-C.
func TestIssue60InterruptedMigrateCanBeRerun(t *testing.T) {
	knownbug.Expect(t, 60, "migrations table is already locked")
	if dsn := os.Getenv("KNOWN_BUG_CHILD_DSN"); dsn != "" {
		issue60Manage(dsn)
	}
	for name, signal := range map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			db := testdb.Postgres(t, issue60Other{})
			var databaseName string
			if err := db.Bun().NewRaw("SELECT current_database()").Scan(ctx, &databaseName); err != nil {
				t.Fatal(err)
			}
			parsed, err := url.Parse(testdb.PostgresDSN(t))
			if err != nil {
				t.Fatal(err)
			}
			parsed.Path = "/" + databaseName

			child := exec.Command(os.Args[0], "-test.run=^TestIssue60InterruptedMigrateCanBeRerun$")
			child.Env = append(os.Environ(), "KNOWN_BUG_CHILD_DSN="+parsed.String())
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(20 * time.Second)
			for running := 0; running == 0; time.Sleep(50 * time.Millisecond) {
				if err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'PgSleep'").Scan(ctx, &running); err != nil {
					t.Fatal(err)
				}
				if time.Now().After(deadline) {
					_ = child.Process.Kill()
					t.Fatal("migration never started")
				}
			}
			if err := child.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			t.Logf("interrupted migrate: %v", child.Wait())

			time.Sleep(4 * time.Second) // the server finishes pg_sleep and rolls back
			if _, err := testdb.Runner(t, db, issue60App{sleep: "0"}).Apply(ctx); err != nil {
				t.Errorf("rerun after %s: %v", name, err)
			}
		})
	}
}

type issue60Other struct{}

func (issue60Other) Name() string { return "other" }
func (issue60Other) MigrationFS() fs.FS {
	return fstest.MapFS{
		"20260801000000_other.tx.up.sql":   {Data: []byte("SELECT 1;")},
		"20260801000000_other.tx.down.sql": {Data: []byte("SELECT 1;")},
	}
}
