package migrations_test

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/migrations"
	"github.com/uptrace/bun"
	bunmigrate "github.com/uptrace/bun/migrate"
)

// The scenarios below run on SQLite from this file and on PostgreSQL from
// runner_bookkeeping_integration_test.go.

type dataOpener func(t *testing.T) *database.DB

func dataSQLite(t *testing.T) *database.DB {
	t.Helper()
	address := "sqlite:" + filepath.Join(t.TempDir(), "app.sqlite")
	db, err := database.Open(context.Background(), database.DefaultSQLiteConfig(address))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// dataMigrations makes files from triples of name, up and down.
func dataMigrations(triples ...string) fstest.MapFS {
	files := fstest.MapFS{}
	for i := 0; i < len(triples); i += 3 {
		files[triples[i]+".tx.up.sql"] = &fstest.MapFile{Data: []byte(triples[i+1])}
		files[triples[i]+".tx.down.sql"] = &fstest.MapFile{Data: []byte(triples[i+2])}
	}
	return files
}

func dataRunner(t *testing.T, db *database.DB, files fs.FS) *migrations.Runner {
	t.Helper()
	return testdb.Runner(t, db, fixtureApp{name: "data", migrations: files})
}

// dataStopAt cancels the context of the first query that holds text, before it
// runs or, with after, once it has.
type dataStopAt struct {
	text   string
	after  bool
	cancel context.CancelFunc
	hit    bool
}

func (hook *dataStopAt) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if hook.hit || hook.after || !strings.Contains(event.Query, hook.text) {
		return ctx
	}
	hook.hit = true
	hook.cancel()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	return cancelled
}

func (hook *dataStopAt) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if hook.after && !hook.hit && strings.Contains(event.Query, hook.text) {
		hook.hit = true
		hook.cancel()
	}
}

func dataExists(db *database.DB, table string) bool {
	_, err := db.Bun().ExecContext(context.Background(), "SELECT * FROM "+table)
	return err == nil
}

func dataApplied(t *testing.T, runner *migrations.Runner) []string {
	t.Helper()
	status, err := runner.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var applied []string
	for _, migration := range status {
		if migration.Applied {
			applied = append(applied, migration.Name)
		}
	}
	return applied
}

const (
	dataFirst  = "20260901000001_first"
	dataSecond = "20260901000002_second"
	dataThird  = "20260901000003_third"
)

func dataTwo() fstest.MapFS {
	return dataMigrations(
		dataFirst, "CREATE TABLE data_first (id int);", "DROP TABLE data_first;",
		dataSecond, "CREATE TABLE data_second (id int);", "DROP TABLE data_second;",
	)
}

// An interruption at any point leaves a migration and its record both done or
// both undone, and running again succeeds. The lock does not stay behind.
func dataInterruptions(t *testing.T, open dataOpener) {
	for _, test := range []struct {
		name, text string
		after      bool
		applied    []string // when Apply was stopped
	}{
		{name: "at a statement", text: "CREATE TABLE data_first", applied: nil},
		{name: "at the record", text: "INSERT INTO godjango_migrations", applied: nil},
		{name: "at the commit", text: "COMMIT", after: true, applied: []string{dataFirst}},
		{name: "in the second migration", text: "CREATE TABLE data_second", applied: []string{dataFirst}},
	} {
		t.Run("apply "+test.name, func(t *testing.T) {
			db := open(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			hook := &dataStopAt{text: test.text, after: test.after, cancel: cancel}
			db.Bun().AddQueryHook(hook)
			names, err := dataRunner(t, db, dataTwo()).Apply(ctx)
			if !hook.hit || !errors.Is(err, context.Canceled) {
				t.Fatalf("Apply = %v, %v (hook hit: %v), want context.Canceled", names, err, hook.hit)
			}
			if !slices.Equal(names, test.applied) {
				t.Errorf("Apply = %v, want %v", names, test.applied)
			}
			runner := dataRunner(t, db, dataTwo())
			if got := dataApplied(t, runner); !slices.Equal(got, test.applied) {
				t.Errorf("recorded = %v, want %v", got, test.applied)
			}
			if got, want := dataExists(db, "data_first"), len(test.applied) > 0; got != want {
				t.Errorf("data_first exists = %v, want %v", got, want)
			}
			if dataExists(db, "data_second") {
				t.Error("data_second exists")
			}
			if _, err := runner.Apply(context.Background()); err != nil {
				t.Fatalf("running again: %v", err)
			}
			if got := dataApplied(t, runner); len(got) != 2 {
				t.Errorf("recorded = %v", got)
			}
		})
	}

	for _, test := range []struct{ name, text string }{
		{"at a statement", "DROP TABLE data_first"},
		{"at the record", "DELETE FROM godjango_migrations"},
	} {
		t.Run("rollback "+test.name, func(t *testing.T) {
			db := open(t)
			if _, err := dataRunner(t, db, dataTwo()).Apply(context.Background()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// The second is rolled back first; the first must survive whole.
			hook := &dataStopAt{text: test.text, cancel: cancel}
			if test.text == "DELETE FROM godjango_migrations" {
				db.Bun().AddQueryHook(&dataSkipFirst{hook: hook})
			} else {
				db.Bun().AddQueryHook(hook)
			}
			names, err := dataRunner(t, db, dataTwo()).Rollback(ctx, migrations.ConfirmRollback)
			if !hook.hit || !errors.Is(err, context.Canceled) {
				t.Fatalf("Rollback = %v, %v, want context.Canceled", names, err)
			}
			if !slices.Equal(names, []string{dataSecond}) {
				t.Errorf("Rollback = %v, want the second only", names)
			}
			runner := dataRunner(t, db, dataTwo())
			if got := dataApplied(t, runner); !slices.Equal(got, []string{dataFirst}) || !dataExists(db, "data_first") {
				t.Errorf("recorded = %v, data_first exists = %v", got, dataExists(db, "data_first"))
			}
			if _, err := runner.Rollback(context.Background(), migrations.ConfirmRollback); err != nil {
				t.Fatalf("running again: %v", err)
			}
			if dataExists(db, "data_first") {
				t.Error("data_first exists")
			}
		})
	}
}

// dataSkipFirst passes on to hook from the second query that matches it.
type dataSkipFirst struct {
	hook    *dataStopAt
	skipped bool
}

func (skip *dataSkipFirst) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if !skip.skipped && strings.Contains(event.Query, skip.hook.text) {
		skip.skipped = true
		return ctx
	}
	return skip.hook.BeforeQuery(ctx, event)
}

func (*dataSkipFirst) AfterQuery(context.Context, *bun.QueryEvent) {}

var dataUnlockStatement = regexp.MustCompile(`DELETE FROM \S+ WHERE table_name = '[^']*'`)

func dataHeldLock(t *testing.T, open dataOpener) {
	ctx := context.Background()
	db := open(t)
	runner := dataRunner(t, db, dataTwo())
	if _, err := runner.Status(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Bun().ExecContext(ctx, "INSERT INTO godjango_migration_locks (table_name) VALUES ('godjango_migrations')"); err != nil {
		t.Fatal(err)
	}
	const statement = "DELETE FROM godjango_migration_locks WHERE table_name = 'godjango_migrations'"
	for name, run := range map[string]func() ([]string, error){
		"Apply":    func() ([]string, error) { return runner.Apply(ctx) },
		"Rollback": func() ([]string, error) { return runner.Rollback(ctx, migrations.ConfirmRollback) },
	} {
		names, err := run()
		if err == nil || !strings.Contains(err.Error(), "another migration may be running") ||
			dataUnlockStatement.FindString(err.Error()) != statement {
			t.Errorf("%s = %v, %v; want the running migration and %q", name, names, err, statement)
		}
	}
	// A refused run does not take the other one's lock away, and the statement
	// of the message does.
	if _, err := runner.Apply(ctx); err == nil {
		t.Fatal("the lock is gone")
	}
	if _, err := db.Bun().ExecContext(ctx, statement); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}

	// A lock that fails for another reason is not reported as held.
	other, cancel := context.WithCancel(ctx)
	defer cancel()
	db.Bun().AddQueryHook(&dataStopAt{text: "INSERT INTO godjango_migration_locks", cancel: cancel})
	if _, err := runner.Apply(other); err == nil || strings.Contains(err.Error(), "another migration may be running") {
		t.Errorf("Apply = %v", err)
	}
}

func dataReports(t *testing.T, open dataOpener) {
	ctx := context.Background()
	db := open(t)
	broken := dataMigrations(
		dataFirst, "CREATE TABLE data_first (id int);", "SELECT * FROM data_missing;",
		dataSecond, "SELECT * FROM data_missing;", "SELECT 1;",
		dataThird, "CREATE TABLE data_third (id int);", "DROP TABLE data_third;",
	)
	names, err := dataRunner(t, db, broken).Apply(ctx)
	if !slices.Equal(names, []string{dataFirst}) || err == nil || !strings.Contains(err.Error(), dataSecond) {
		t.Fatalf("Apply = %v, %v", names, err)
	}
	if dataExists(db, "data_third") {
		t.Error("a migration after the failed one ran")
	}

	mended := dataMigrations(
		dataFirst, "CREATE TABLE data_first (id int);", "SELECT * FROM data_missing;",
		dataSecond, "CREATE TABLE data_second (id int);", "DROP TABLE data_second;",
		dataThird, "CREATE TABLE data_third (id int);", "DROP TABLE data_third;",
	)
	runner := dataRunner(t, db, mended)
	if names, err := runner.Apply(ctx); err != nil || !slices.Equal(names, []string{dataSecond, dataThird}) {
		t.Fatalf("Apply = %v, %v", names, err)
	}
	if names, err := runner.Apply(ctx); err != nil || len(names) != 0 {
		t.Fatalf("Apply with nothing pending = %v, %v", names, err)
	}
	// The two of one run are one group; the one before is another.
	if names, err := runner.Rollback(ctx, migrations.ConfirmRollback); err != nil ||
		!slices.Equal(names, []string{dataSecond, dataThird}) {
		t.Fatalf("Rollback = %v, %v", names, err)
	}
	if names, err := runner.Rollback(ctx, migrations.ConfirmRollback); err == nil || len(names) != 0 ||
		!strings.Contains(err.Error(), dataFirst) {
		t.Fatalf("failing Rollback = %v, %v", names, err)
	}

	// A rollback that fails part way reports what it undid.
	db = open(t)
	halfway := dataMigrations(
		dataFirst, "SELECT 1;", "SELECT * FROM data_missing;",
		dataSecond, "SELECT 1;", "SELECT 1;",
	)
	runner = dataRunner(t, db, halfway)
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	names, err = runner.Rollback(ctx, migrations.ConfirmRollback)
	if !slices.Equal(names, []string{dataSecond}) || err == nil || !strings.Contains(err.Error(), dataFirst) {
		t.Fatalf("Rollback = %v, %v", names, err)
	}
	if got := dataApplied(t, runner); !slices.Equal(got, []string{dataFirst}) {
		t.Errorf("recorded = %v", got)
	}
}

func dataUnknownGroup(t *testing.T, open dataOpener) {
	ctx := context.Background()
	db := open(t)
	files := []string{
		dataFirst, "CREATE TABLE data_log (name text); CREATE TABLE data_first (id int);", "DROP TABLE data_first;",
		dataSecond, "CREATE TABLE data_second (id int);", "INSERT INTO data_log VALUES ('second'); DROP TABLE data_second;",
		dataThird, "CREATE TABLE data_third (id int);", "INSERT INTO data_log VALUES (CASE WHEN EXISTS (SELECT 1 FROM data_log) THEN 'late third' ELSE 'third' END); DROP TABLE data_third;",
	}
	all := dataRunner(t, db, dataMigrations(files...))
	if _, err := dataRunner(t, db, dataMigrations(files[:3]...)).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := all.Apply(ctx); err != nil {
		t.Fatal(err)
	}

	// A build without any of the last group, or without a part of it.
	for _, known := range [][]string{files[:3], files[:6], nil} {
		names, err := dataRunner(t, db, dataMigrations(known...)).Rollback(ctx, migrations.ConfirmRollback)
		if err == nil || len(names) != 0 || !strings.Contains(err.Error(), "20260901000003") {
			t.Errorf("Rollback knowing %d = %v, %v", len(known)/3, names, err)
		}
		if got := dataApplied(t, all); len(got) != 3 {
			t.Fatalf("recorded = %v", got)
		}
	}

	// Newest first, and only the last group. An unknown migration in an older
	// group is no obstacle.
	newer := dataRunner(t, db, dataMigrations(files[3:]...))
	names, err := newer.Rollback(ctx, migrations.ConfirmRollback)
	if err != nil || !slices.Equal(names, []string{dataSecond, dataThird}) {
		t.Fatalf("Rollback = %v, %v", names, err)
	}
	var order []string
	if err := db.Bun().NewRaw("SELECT name FROM data_log").Scan(ctx, &order); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"third", "second"}) {
		t.Errorf("rolled back in the order %v", order)
	}
	if !dataExists(db, "data_first") {
		t.Error("an older group was rolled back")
	}
}

// dataBunMigrator is Bun's own migrator over the same tables, which is what
// recorded the migrations of an existing database.
func dataBunMigrator(t *testing.T, db *database.DB, files fs.FS) *bunmigrate.Migrator {
	t.Helper()
	collected := bunmigrate.NewMigrations()
	if err := collected.Discover(files); err != nil {
		t.Fatal(err)
	}
	config := migrations.DefaultRunnerConfig()
	migrator := bunmigrate.NewMigrator(db.Bun(), collected,
		bunmigrate.WithTableName(config.Table),
		bunmigrate.WithLocksTableName(config.LocksTable),
		bunmigrate.WithMarkAppliedOnSuccess(true))
	if err := migrator.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	return migrator
}

func dataGroups(t *testing.T, db *database.DB) []string {
	t.Helper()
	var rows []string
	if err := db.Bun().NewRaw("SELECT name || ':' || CAST(group_id AS text) FROM godjango_migrations ORDER BY name").
		Scan(context.Background(), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func dataBunCompatibility(t *testing.T, open dataOpener) {
	ctx := context.Background()
	one := dataMigrations(dataFirst, "CREATE TABLE data_first (id int);", "DROP TABLE data_first;")
	two := dataTwo()
	want := []string{"20260901000001:1", "20260901000002:2"}

	t.Run("Bun first, then the runner", func(t *testing.T) {
		db := open(t)
		if _, err := dataBunMigrator(t, db, one).Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		runner := dataRunner(t, db, two)
		if got := dataApplied(t, runner); !slices.Equal(got, []string{dataFirst}) {
			t.Fatalf("applied = %v", got)
		}
		if names, err := runner.Apply(ctx); err != nil || !slices.Equal(names, []string{dataSecond}) {
			t.Fatalf("Apply = %v, %v", names, err)
		}
		if got := dataGroups(t, db); !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
		for range 2 {
			if _, err := runner.Rollback(ctx, migrations.ConfirmRollback); err != nil {
				t.Fatal(err)
			}
		}
		if dataExists(db, "data_first") || dataExists(db, "data_second") {
			t.Error("the runner did not undo what Bun recorded")
		}
	})

	t.Run("the runner first, then Bun", func(t *testing.T) {
		db := open(t)
		if _, err := dataRunner(t, db, one).Apply(ctx); err != nil {
			t.Fatal(err)
		}
		older := dataBunMigrator(t, db, two)
		group, err := older.Migrate(ctx)
		if err != nil || len(group.Migrations) != 1 || group.ID != 2 {
			t.Fatalf("Bun applied %v, %v", group, err)
		}
		if got := dataGroups(t, db); !slices.Equal(got, want) {
			t.Errorf("rows = %v, want %v", got, want)
		}
		applied, err := older.AppliedMigrations(ctx)
		if err != nil || len(applied) != 2 {
			t.Fatalf("Bun reads %v, %v", applied, err)
		}
		for _, row := range applied {
			if row.ID == 0 || row.MigratedAt.IsZero() {
				t.Errorf("row = %+v", row)
			}
		}
		for range 2 {
			if _, err := older.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if dataExists(db, "data_first") || dataExists(db, "data_second") {
			t.Error("Bun did not undo what the runner recorded")
		}
	})
}

// dataBlockAt holds the first query with text until release is closed.
type dataBlockAt struct {
	text             string
	reached, release chan struct{}
	once             sync.Once
}

func (hook *dataBlockAt) BeforeQuery(ctx context.Context, event *bun.QueryEvent) context.Context {
	if strings.Contains(event.Query, hook.text) {
		hook.once.Do(func() {
			close(hook.reached)
			<-hook.release
		})
	}
	return ctx
}

func (*dataBlockAt) AfterQuery(context.Context, *bun.QueryEvent) {}

// Two processes on one file: while the first one's migration holds the write
// lock, the second is told that a migration is running, not that the database
// is busy.
func TestSQLiteRunningMigrationIsReportedToAnotherProcess(t *testing.T) {
	ctx := context.Background()
	address := "sqlite:" + filepath.Join(t.TempDir(), "app.sqlite")
	open := func() *database.DB {
		db, err := database.Open(ctx, database.DefaultSQLiteConfig(address))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	running, waiting := open(), open()
	// Not waiting for the busy timeout keeps the test short.
	if _, err := waiting.Bun().ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil {
		t.Fatal(err)
	}
	hook := &dataBlockAt{text: "CREATE TABLE data_first", reached: make(chan struct{}), release: make(chan struct{})}
	running.Bun().AddQueryHook(hook)
	first := dataRunner(t, running, dataTwo())
	done := make(chan error, 1)
	go func() {
		_, err := first.Apply(ctx)
		done <- err
	}()
	<-hook.reached
	_, err := dataRunner(t, waiting, dataTwo()).Apply(ctx)
	close(hook.release)
	if err == nil || !strings.Contains(err.Error(), "another migration may be running") {
		t.Errorf("second Apply = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteInterruptedRunCanBeRepeated(t *testing.T) { dataInterruptions(t, dataSQLite) }

func TestSQLiteHeldLockSaysHowToRemoveIt(t *testing.T) { dataHeldLock(t, dataSQLite) }

func TestSQLiteRunsReportWhatWentThrough(t *testing.T) { dataReports(t, dataSQLite) }

func TestSQLiteRollbackOfAnUnknownGroup(t *testing.T) { dataUnknownGroup(t, dataSQLite) }

func TestSQLiteBookkeepingIsWhatBunWrites(t *testing.T) {
	dataBunCompatibility(t, dataSQLite)

	// The time is text in the database, in one format whoever wrote it.
	ctx := context.Background()
	db := dataSQLite(t)
	if _, err := dataBunMigrator(t, db, dataMigrations(dataFirst, "SELECT 1;", "SELECT 1;")).Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := dataRunner(t, db, dataTwo()).Apply(ctx); err != nil {
		t.Fatal(err)
	}
	var times []string
	if err := db.Bun().NewRaw("SELECT typeof(migrated_at) || ' ' || CAST(migrated_at AS text) FROM godjango_migrations").Scan(ctx, &times); err != nil {
		t.Fatal(err)
	}
	format := regexp.MustCompile(`^text \d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`)
	for _, written := range times {
		if !format.MatchString(written) {
			t.Errorf("migrated_at = %q", written)
		}
	}
}
