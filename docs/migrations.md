# Explicit migrations

GoDjangGo uses Bun's mature SQL migrator with a stricter project-level
contract. It does not infer schema changes from Go structs.

Apps opt in explicitly:

```go
//go:embed migrations/*.sql
var migrationFiles embed.FS

func (App) MigrationFS() fs.FS {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}
```

Migration files are pairs, and every file runs in one transaction, whether or
not its name contains `.tx`:

```text
20260731033456_add_books.tx.up.sql
20260731033456_add_books.tx.down.sql
```

The 14-digit UTC timestamp is the global identity. It must be unique across
every registered app. Both files are required. Collection fails before touching
the database when names, identities, or pairs are invalid.

## Scaffolding

The CLI `makemigration <name>` command calls the framework scaffolder:

```go
files, err := (migrations.Scaffolder{}).Create(directory, "add_books")
```

The scaffolder writes deterministic UTC names, accepts only safe lowercase
names, and refuses to overwrite either side of an existing pair. This is
explicit file creation, not Django-style model diffing. The plural
`makemigrations` command remains reserved.

## Running

Construct the catalog from the validated project and pair it with the framework
database:

```go
catalog, err := migrations.CollectForDialect(configured, db.Dialect())
if err != nil {
	return err
}
runner, err := migrations.NewRunner(
	db,
	catalog,
	migrations.DefaultRunnerConfig(),
)
if err != nil {
	return err
}

applied, err := runner.Apply(ctx)
if err != nil {
	return err
}
status, err := runner.Status(ctx)
```

`migrations.Collect` is the same for PostgreSQL.

Apply acquires Bun's database-backed migration lock and runs the pending
migrations in order, as one group. The row that records a migration is written
in the migration's own transaction, so an interruption at any moment leaves both
or neither, and running it again succeeds. A failed migration rolls back its
SQL, remains pending, and reports its stable identity. That includes a migration
whose statements all succeed and whose COMMIT fails, as a deferred constraint
can make it. `Apply` returns the names of the migrations that went through, and
none for an empty catalog, which `godjango migrate` reports as
`No migrations to apply.`

The SQL of a file runs as it is written, so blank lines inside a quoted string or
a function body are data. Only the line ending is normalised: CRLF is read as LF.
A line holding `--bun:split` cuts the file into statements that are sent one
after the other, still in the one transaction. Any other `--bun:` line fails the
migration.

Rollback is destructive and requires explicit intent:

```go
rolledBack, err := runner.Rollback(ctx, migrations.ConfirmRollback)
```

`Rollback` rolls back the last applied group, newest migration first, and
returns the names of those that went through. When the build does not have one
of the migrations of that group, it names them and changes nothing.

The runner releases its lock with a fresh bounded context even when the
migration context is canceled. A process that was killed leaves the lock behind.
The next run then says that another migration may be running, and gives the
statement that removes the lock:

```sql
DELETE FROM godjango_migration_locks WHERE table_name = 'godjango_migrations';
```

Run it only when no migration is running; GoDjangGo does not steal a lock.

## Foreign keys on SQLite

On SQLite every migration, up and down, runs with foreign keys switched off on
its connection, so that a table can be rebuilt without losing the rows of its
child tables. Before the commit the foreign keys are checked: a migration that
leaves more violations than it found fails, is rolled back and stays pending, and
the error names the table and the parent table. `ON DELETE` and `ON UPDATE`
actions do not run inside a migration: a migration that deletes parent rows
deletes the child rows itself, or fails that check.

## Integration tests

Real PostgreSQL verification requires a dedicated database:

```bash
GODJANGO_TEST_DATABASE_URL=postgres://... \
	go test -tags=integration ./migrations
```

The suite verifies ordering, apply/no-op behavior, row persistence, rollback,
failed-transaction cleanup, pending status, and concurrent lock rejection.

## Dialect-specific SQL

`migrations.CollectForDialect(project, db.Dialect())` selects a per-file dialect
variant such as `20260731033456_add_books.sqlite.up.sql` before falling back to
`20260731033456_add_books.tx.up.sql`. Selection is independent for up and down
files, so one side may use shared SQL. The runner runs the selected SQL in a
transaction. The built-in auth app uses SQLite variants and shared PostgreSQL
files; portable app migrations need only the shared pair.
