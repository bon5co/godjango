// Package migrations provides explicit app-owned Bun SQL migrations.
package migrations

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/project"
	"github.com/uptrace/bun"
	bunmigrate "github.com/uptrace/bun/migrate"
)

var (
	ErrInvalidCatalog       = errors.New("godjango migrations: invalid catalog")
	ErrRollbackConfirmation = errors.New("godjango migrations: rollback confirmation required")
)

const (
	lockTimeout    = 10 * time.Second
	cleanupTimeout = 5 * time.Second
)

var (
	fileNamePattern = regexp.MustCompile(
		`^(\d{14})_([0-9a-z_-]+)(?:\.(postgres|sqlite))?(?:\.tx)?\.(up|down)\.sql$`,
	)
	scaffoldNamePattern = regexp.MustCompile(`^[0-9a-z][0-9a-z_-]*$`)
)

// Provider is implemented explicitly by apps that own SQL migrations.
type Provider interface {
	MigrationFS() fs.FS
}

type Catalog struct {
	migrations *bunmigrate.Migrations
	sql        map[string]migrationSQL // by identity
	names      []string
}

type migrationSQL struct{ up, down string }

func Collect(configured *project.Project) (*Catalog, error) {
	return CollectForDialect(configured, "postgres")
}

func CollectForDialect(configured *project.Project, dialect string) (*Catalog, error) {
	if configured == nil {
		return nil, fmt.Errorf("%w: project is nil", ErrInvalidCatalog)
	}
	if dialect != "postgres" && dialect != "sqlite" {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ErrInvalidCatalog, dialect)
	}

	type pair struct {
		name  string
		app   string
		files map[string][]byte
	}
	pairs := make(map[string]*pair)

	for _, app := range configured.Apps() {
		provider, ok := app.(Provider)
		if !ok {
			continue
		}
		appFS := provider.MigrationFS()
		if appFS == nil {
			return nil, fmt.Errorf("%w: app %s returned a nil filesystem", ErrInvalidCatalog, app.Name())
		}
		err := fs.WalkDir(appFS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			base := filepath.Base(path)
			if !strings.HasSuffix(base, ".sql") {
				return nil
			}
			matches := fileNamePattern.FindStringSubmatch(base)
			if matches == nil {
				return fmt.Errorf(
					"%w: app %s has invalid migration filename %q",
					ErrInvalidCatalog,
					app.Name(),
					base,
				)
			}
			identity := matches[1]
			name := identity + "_" + matches[2]
			current, exists := pairs[identity]
			if exists && (current.name != name || current.app != app.Name()) {
				return fmt.Errorf(
					"%w: migration identity %s is duplicated by %s and %s",
					ErrInvalidCatalog,
					identity,
					current.name,
					name,
				)
			}
			if !exists {
				current = &pair{name: name, app: app.Name(), files: make(map[string][]byte)}
				pairs[identity] = current
			}
			variant := matches[3]
			direction := matches[4]
			key := variant + "/" + direction
			if _, exists := current.files[key]; exists {
				return fmt.Errorf("%w: duplicate %s migration %s", ErrInvalidCatalog, key, name)
			}
			content, err := fs.ReadFile(appFS, path)
			if err != nil {
				return err
			}
			current.files[key] = content
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	names := make([]string, 0, len(pairs))
	collected := bunmigrate.NewMigrations()
	contents := make(map[string]migrationSQL, len(pairs))
	for _, identity := range slices.Sorted(maps.Keys(pairs)) {
		pair := pairs[identity]
		sides := make(map[string]string, 2)
		for _, direction := range []string{"up", "down"} {
			content, ok := pair.files[dialect+"/"+direction]
			if !ok {
				content, ok = pair.files["/"+direction]
			}
			if !ok {
				return nil, fmt.Errorf("%w: migration %s requires %s SQL for %s", ErrInvalidCatalog, pair.name, direction, dialect)
			}
			sides[direction] = string(content)
		}
		collected.Add(bunmigrate.Migration{
			Name:    identity,
			Comment: strings.TrimPrefix(pair.name, identity+"_"),
		})
		contents[identity] = migrationSQL{up: sides["up"], down: sides["down"]}
		names = append(names, pair.name)
	}
	return &Catalog{migrations: collected, sql: contents, names: names}, nil
}

// splitStatements cuts a migration at its "--bun:split" lines, the one
// directive there is. Everything else stays as it is, except that a line may
// end in CRLF: a checkout on Windows must not change what a string holds. Bun's
// own file runner is not used, because it edits the text on the way: v1.3.0
// drops blank lines, also those inside a quoted string or a function body, and
// it refuses a line longer than 64 KiB.
func splitStatements(content string) ([]string, error) {
	var statements []string
	var current strings.Builder
	flush := func() {
		if strings.TrimSpace(current.String()) != "" {
			statements = append(statements, current.String())
		}
		current.Reset()
	}
	for line := range strings.Lines(content) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if directive, found := strings.CutPrefix(line, "--bun:"); found {
			if directive != "split" {
				return nil, fmt.Errorf("godjango migrations: unknown directive %q", line)
			}
			flush()
			continue
		}
		current.WriteString(line)
		current.WriteByte('\n')
	}
	flush()
	return statements, nil
}

func (catalog *Catalog) Names() []string {
	return append([]string(nil), catalog.names...)
}

type ScaffoldFiles struct {
	UpPath   string
	DownPath string
}

type Scaffolder struct {
	Now func() time.Time
}

func (scaffolder Scaffolder) Create(directory, name string) (ScaffoldFiles, error) {
	if !scaffoldNamePattern.MatchString(name) {
		return ScaffoldFiles{}, fmt.Errorf("godjango migrations: invalid migration name %q", name)
	}
	now := time.Now
	if scaffolder.Now != nil {
		now = scaffolder.Now
	}
	prefix := now().UTC().Format("20060102150405") + "_" + name + ".tx."
	files := ScaffoldFiles{
		UpPath:   filepath.Join(directory, prefix+"up.sql"),
		DownPath: filepath.Join(directory, prefix+"down.sql"),
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return ScaffoldFiles{}, err
	}
	for _, path := range []string{files.UpPath, files.DownPath} {
		if _, err := os.Stat(path); err == nil {
			return ScaffoldFiles{}, fmt.Errorf("godjango migrations: refusing to overwrite %s", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return ScaffoldFiles{}, err
		}
	}
	if err := writeExclusive(files.UpPath); err != nil {
		return ScaffoldFiles{}, err
	}
	if err := writeExclusive(files.DownPath); err != nil {
		_ = os.Remove(files.UpPath)
		return ScaffoldFiles{}, err
	}
	return files, nil
}

type RunnerConfig struct {
	Table      string
	LocksTable string
}

func DefaultRunnerConfig() RunnerConfig {
	return RunnerConfig{
		Table:      "godjango_migrations",
		LocksTable: "godjango_migration_locks",
	}
}

type Status struct {
	Name    string
	Comment string
	Applied bool
}

// Runner applies and rolls back the migrations of a catalog. Every migration
// file runs in one transaction together with the row that records it, so an
// interrupted run leaves both or neither. On SQLite foreign keys are off while a
// migration runs, which is why ON DELETE and ON UPDATE actions do not happen
// there, and they are checked before the commit.
type Runner struct {
	migrator *bunmigrate.Migrator
	db       *bun.DB
	dialect  string
	catalog  *Catalog
	config   RunnerConfig
}

func NewRunner(db *database.DB, catalog *Catalog, config RunnerConfig) (*Runner, error) {
	if db == nil || catalog == nil {
		return nil, errors.New("godjango migrations: database and catalog are required")
	}
	if config.Table == "" || config.LocksTable == "" {
		return nil, errors.New("godjango migrations: bookkeeping table names are required")
	}
	return &Runner{
		migrator: bunmigrate.NewMigrator(
			db.Bun(),
			catalog.migrations,
			bunmigrate.WithTableName(config.Table),
			bunmigrate.WithLocksTableName(config.LocksTable),
		),
		db:      db.Bun(),
		dialect: db.Dialect(),
		catalog: catalog,
		config:  config,
	}, nil
}

func (runner *Runner) Status(ctx context.Context) ([]Status, error) {
	if err := runner.migrator.Init(ctx); err != nil {
		return nil, err
	}
	current, err := runner.migrator.MigrationsWithStatus(ctx)
	if err != nil {
		return nil, err
	}
	status := make([]Status, len(current))
	for index, migration := range current {
		status[index] = Status{
			Name:    migration.Name + "_" + migration.Comment,
			Comment: migration.Comment,
			Applied: migration.IsApplied(),
		}
	}
	return status, nil
}

// Apply runs the pending migrations in order, as one group, and returns the
// names of those that went through. With an error they are the ones before the
// migration it names, which stays pending.
func (runner *Runner) Apply(ctx context.Context) (names []string, resultErr error) {
	resultErr = runner.locked(ctx, func() error {
		applied, err := runner.migrator.AppliedMigrations(ctx)
		if err != nil {
			return err
		}
		done := make(map[string]bool, len(applied))
		for _, row := range applied {
			done[row.Name] = true
		}
		group := applied.LastGroupID() + 1
		for _, migration := range runner.catalog.migrations.Sorted() {
			if done[migration.Name] {
				continue
			}
			name := migration.Name + "_" + migration.Comment
			row := &bunmigrate.Migration{Name: migration.Name, GroupID: group}
			err := runner.run(ctx, runner.catalog.sql[migration.Name].up, func(ctx context.Context, tx bun.Tx) error {
				_, err := tx.NewInsert().Model(row).ModelTableExpr(runner.config.Table).Exec(ctx)
				return err
			})
			if err != nil {
				return migrationError(ctx, name, "up", err)
			}
			names = append(names, name)
		}
		return nil
	})
	return names, resultErr
}

type RollbackConfirmation string

const ConfirmRollback RollbackConfirmation = "rollback-last-group"

// Rollback rolls back the last group the database records, newest migration
// first, and returns the names of those that went through. It changes nothing
// when this build does not have one of the migrations of that group.
func (runner *Runner) Rollback(
	ctx context.Context,
	confirmation RollbackConfirmation,
) (names []string, resultErr error) {
	if confirmation != ConfirmRollback {
		return nil, ErrRollbackConfirmation
	}
	resultErr = runner.locked(ctx, func() error {
		applied, err := runner.migrator.AppliedMigrations(ctx)
		if err != nil {
			return err
		}
		last := applied.LastGroupID()
		if last == 0 {
			return nil
		}
		var group []bunmigrate.Migration
		for _, row := range applied {
			if row.GroupID == last {
				group = append(group, row)
			}
		}
		slices.SortFunc(group, func(a, b bunmigrate.Migration) int {
			return strings.Compare(b.Name, a.Name)
		})

		comments := make(map[string]string)
		for _, migration := range runner.catalog.migrations.Sorted() {
			comments[migration.Name] = migration.Comment
		}
		var unknown []string
		for _, row := range group {
			if _, known := comments[row.Name]; !known {
				unknown = append(unknown, row.Name)
			}
		}
		if len(unknown) != 0 {
			slices.Sort(unknown)
			return fmt.Errorf(
				"godjango migrations: nothing was rolled back: the last applied group (%d) has migrations this build does not have: %s",
				last,
				strings.Join(unknown, ", "),
			)
		}

		for _, row := range group {
			name := row.Name + "_" + comments[row.Name]
			err := runner.run(ctx, runner.catalog.sql[row.Name].down, func(ctx context.Context, tx bun.Tx) error {
				_, err := tx.NewDelete().Model(&row).ModelTableExpr(runner.config.Table).Where("id = ?", row.ID).Exec(ctx)
				return err
			})
			if err != nil {
				return migrationError(ctx, name, "down", err)
			}
			names = append(names, name)
		}
		return nil
	})
	slices.Sort(names)
	return names, resultErr
}

// locked runs work while this runner holds the migration lock.
func (runner *Runner) locked(ctx context.Context, work func() error) (resultErr error) {
	// On SQLite a migration in another process holds the write lock, so either
	// step can be what meets it.
	if err := runner.migrator.Init(ctx); err != nil {
		return runner.explainHeldLock(ctx, err)
	}
	if err := runner.lock(ctx); err != nil {
		return runner.explainHeldLock(ctx, err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		resultErr = errors.Join(resultErr, runner.migrator.Unlock(unlockCtx))
	}()
	return work()
}

func (runner *Runner) lock(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Not cancelled part way: a lock row that was written but reported as
	// failed would stay.
	lockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockTimeout)
	defer cancel()
	return runner.migrator.Lock(lockCtx)
}

// explainHeldLock says what to do when the lock row is there. Bun calls every
// failure to write it "already locked", so the row is what tells.
func (runner *Runner) explainHeldLock(ctx context.Context, cause error) error {
	if ctx.Err() != nil {
		return cause
	}
	queryCtx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	table := runner.db.QueryGen().FormatQuery(runner.config.Table)
	held, err := runner.db.NewSelect().
		TableExpr(runner.config.LocksTable).
		Where("table_name = ?", table).
		Exists(queryCtx)
	if err != nil || !held {
		return cause
	}
	return fmt.Errorf(
		"godjango migrations: another migration may be running (%w). If the process that held the lock was killed, remove the lock with: DELETE FROM %s WHERE table_name = '%s'",
		cause,
		runner.config.LocksTable,
		strings.ReplaceAll(table, "'", "''"),
	)
}

// run executes one migration file and writes its bookkeeping row in one
// transaction, whose COMMIT error is the error of the migration.
func (runner *Runner) run(
	ctx context.Context,
	content string,
	record func(context.Context, bun.Tx) error,
) error {
	statements, err := splitStatements(content)
	if err != nil {
		return err
	}
	if runner.dialect == "sqlite" {
		return runSQLite(ctx, runner.db, statements, record)
	}
	return runner.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		// The row goes first: the statements may change the search path or the
		// role for the rest of the transaction.
		if err := record(ctx, tx); err != nil {
			return err
		}
		return execute(ctx, tx, statements)
	})
}

// runSQLite runs a migration with foreign keys switched off, so that a table
// can be rebuilt without ON DELETE actions emptying the tables that point at
// it. What the keys would have refused is checked before the commit instead.
func runSQLite(
	ctx context.Context,
	db *bun.DB,
	statements []string,
	record func(context.Context, bun.Tx) error,
) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	// Until the connection is back nothing may use db: there may be only one.
	defer returnConnection(ctx, conn)

	// Before the transaction: inside one this PRAGMA does nothing.
	if err := switchForeignKeys(ctx, conn, false); err != nil {
		return err
	}
	// Not bound to ctx: database/sql would roll the transaction back from
	// another goroutine, possibly after the foreign keys are switched back on.
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	committing := false
	defer func() {
		if !committing {
			_ = tx.Rollback()
		}
	}()

	before, err := checkForeignKeys(ctx, tx)
	if err != nil {
		return err
	}
	if err := execute(ctx, tx, statements); err != nil {
		return err
	}
	if err := record(ctx, tx); err != nil {
		return err
	}
	after, err := checkForeignKeys(ctx, tx)
	if err != nil {
		return err
	}
	if err := after.newViolations(before); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	committing = true
	if err := tx.Commit(); err != nil {
		// SQLite keeps the transaction open after some failed commits, while
		// database/sql is done with it.
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		return err
	}
	return nil
}

func execute(ctx context.Context, tx bun.Tx, statements []string) error {
	for _, statement := range statements {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func switchForeignKeys(ctx context.Context, conn bun.Conn, on bool) error {
	statement, want := "PRAGMA foreign_keys = OFF", 0
	if on {
		statement, want = "PRAGMA foreign_keys = ON", 1
	}
	if _, err := conn.ExecContext(ctx, statement); err != nil {
		return err
	}
	var got int
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("godjango migrations: %s had no effect", statement)
	}
	return nil
}

// returnConnection switches foreign keys on again and gives the connection back.
func returnConnection(ctx context.Context, conn bun.Conn) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := switchForeignKeys(cleanupCtx, conn, true); err != nil {
		// A connection without foreign keys must not serve anyone else.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = conn.Close()
}

func writeExclusive(path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.WriteString("-- Write SQL here.\n"); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func migrationError(ctx context.Context, name, direction string, err error) error {
	// SQLite reports a cancelled statement as "interrupted".
	if cause := ctx.Err(); cause != nil && !errors.Is(err, cause) {
		return fmt.Errorf("%s: %s: %w: %w", name, direction, cause, err)
	}
	return fmt.Errorf("%s: %s: %w", name, direction, err)
}
