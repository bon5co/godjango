# Management CLI

GoDjangGo uses Django's familiar management-command vocabulary with compiled,
explicit Go registration.

The installed `godjango` binary owns global help, version reporting, project
discovery, and `startproject`. For every project command it walks upward to the
`.godjango` marker, builds that project's `cmd/manage` program through the Go
build cache, and executes it from the project root. The project's pinned
GoDjangGo module version therefore owns command behavior. Applications and
custom commands are registered in Go source; there is no package scanning,
runtime plugin loading, or hidden `init` registration.

## Creating a project

```bash
godjango startproject bookshelf                     # PostgreSQL, DATABASE_URL required
godjango startproject --db sqlite bookshelf         # SQLite in ./db.sqlite
godjango startproject --orgs bookshelf              # with organizations
godjango startproject --db sqlite --orgs bookshelf  # flags may come in either order
```

`--db postgres|sqlite` picks the database (default `postgres`). `--orgs` adds
organizations: every user gets a personal organization, and the project serves
`/`, `/orgs/` and the `/o/{slug}/` pages. It records `orgs=true` in the
`.godjango` marker, lists `orgs.App` after `auth.App` in
`internal/project/apps.go`, and wires the hook, the routes and the invitation
sender into `internal/project/site.go`, and registers the `setorgowner` command
in `internal/project/commands.go`. `godjango startapp` adds to
`apps.go` and leaves `orgs.App` where it is; in a project without `--orgs` it
never adds it. The generated project, its files and the invitation sender are
described in [organizations](organizations.md).

A name Go cannot build a module under is refused before anything is written: a
Go keyword, `main`, `vendor`, `internal`, `testdata` and the first path element
of a standard library package, such as `cmd`, `go` or `net`. When
`startproject` fails after it created the directory, it removes it, and the
same command can be run again. A directory that existed before is not touched.

Any other argument shape prints
`usage: godjango startproject [--db postgres|sqlite] [--orgs] <name>` and exits
with the usage status, creating nothing.

## Unit tests

Run the project's ordinary Go unit suite from the project root or any nested
directory:

```bash
godjango test
godjango test -v
godjango test ./apps/books/...
godjango test -- -race -count=1 ./...
```

The default is exactly `go test ./...`. It does not load project settings,
connect to PostgreSQL, run migrations, start a server, or enable build tags.
Arguments after `--` pass to `go test` without reinterpretation. A call that
names no package, one with flags only, tests `./...`. A package argument is
used as given. The value of a flag is not taken for a package: `-name=value`
stands alone, and `-name` takes the next argument unless it is a switch of
`go build` or `go test`, such as `-v` or `-race`. Nothing after `-args` is
looked at. Output, errors, interrupts, and exit status pass through the manager.

Integration and browser suites stay explicit:

```bash
go test -tags=integration ./...
go test -tags=e2e ./...
```

GoDjangGo does not emulate Django's test-database lifecycle. Integration
fixtures own their PostgreSQL database and migration setup.

## Project commands

```bash
godjango startapp library
godjango check
godjango makemigration create_books --app library
godjango migrate
godjango migrationstatus
godjango createsuperuser --username root --email root@example.com --password-stdin
godjango changepassword root --password-stdin
godjango dbshell
godjango runserver
```

## Creating an app

`startapp` writes `apps/NAME` and adds the app to
`internal/project/apps.go` and `internal/project/commands.go`. It changes
nothing else in those files, whether the generator wrote them or somebody edited
them since, and applies `gofmt`. The new entry goes before the first app of the
project whose name sorts after it, else to the end. In a function that does not
end in a `return`, each list it returns is ordered this way, and every other
`return` gets the entry at its end. Each file is replaced in one step, so a
write that fails, on a full disk for one, leaves it as it was; its mode stays,
and a symbolic link is followed. The app is imported under
its own name, or as `NAMEapp` when the file already uses that name. When a file
has no `Apps` or `Commands` function, or cannot be parsed, `startapp` says which
line to add by hand and leaves nothing behind. A missing `apps.go` or
`commands.go` is written, unless another file of the package declares its
function: then `startapp` names that file and the line to add.

These names are refused before anything is written: Go keywords, `main`,
`init`, `internal`, `vendor`, `testdata`, `documentation`, `auth`, `orgs` and
the name of an app the project already registers.

## Migrations and users

`makemigration` creates paired transactional `.up.sql` and `.down.sql` files
inside a registered app. It never guesses a schema diff. `migrate` and
`migrationstatus` collect migrations from the explicit compiled app registry.

Generated projects register the built-in auth app. User commands call the same
auth manager and Bun store as application code. Passwords come from one line on
stdin when `--password-stdin` is present. For non-interactive automation,
`createsuperuser` also accepts `GODJANGO_SUPERUSER_PASSWORD`, and
`changepassword` accepts `GODJANGO_PASSWORD`. Passwords are never command-line
arguments or output. With a terminal and no automation option, both commands
use a no-echo, confirmed password prompt; Ctrl-C at a prompt ends the command
at once with status 130 and leaves the echo of the terminal on. `createsuperuser` prompts for missing
identity fields; `--noinput` instead requires flags or the corresponding
`GODJANGO_SUPERUSER_*` variables.

Database, migration, auth, shell, and server services load lazily. `test` and
source-only commands do not open a database. Database-owning commands always
close their pool before returning. Generated runtime settings declare
`DATABASE_URL` as required for PostgreSQL projects and defaulting to
`sqlite:./db.sqlite` for SQLite projects, with `DEBUG=false`, `PORT=0` (not set)
and `TRUST_PROXY_HEADERS=false` as explicit optional defaults; a missing or
empty required value fails before the server listens or a database command
begins.

`dbshell` runs `psql`, or `sqlite3` for a SQLite project, on the database of the
project, see [database](database.md). `runserver` takes at most one address and
else listens on `127.0.0.1` with `PORT`, or on `127.0.0.1:8000`. It takes no
flags: an argument that starts with `-` is wrong usage and no server is started,
and `--help` or `-h` prints the usage.

A `startproject` that is interrupted ends `go mod tidy` together with the
programs it started, and removes the directory it made.

## Terminals, signals and exit statuses

When the standard input is a terminal, the programs the CLI starts (`go build`,
`go test`, the manager, the server, `psql`, `sqlite3`) stay in its process
group: they can read the terminal, and Ctrl-C, Ctrl-\ and Ctrl-Z reach all of
them. Otherwise they run in a group of their own, and SIGINT, SIGTERM and SIGHUP
are forwarded to it.

A command that runs in the manager (`check`, `makemigration`, `migrate`,
`migrationstatus`, `startapp`, the user commands and your own) has its context
cancelled on SIGINT, SIGTERM and SIGHUP. A further signal more than a second
after the first ends the process at once. A signal the process was started to
ignore, as under `nohup`, stays ignored. An interrupted `migrate` can be run
again.

| Status | Meaning |
| --- | --- |
| 0 | success |
| 1 | the command failed |
| 2 | wrong usage: unknown command or flag, wrong number of arguments, an invalid name |
| 130 | cancelled; 143 after SIGTERM, 129 after SIGHUP, 131 after SIGQUIT |

A built-in command whose context was cancelled by the caller of
`ExecuteProject` or `ExecuteGlobal` exits with 130. A command that returns a
`*management.ExitError` exits with its code. The CLI
reports no error for having been interrupted. `dbshell` returns the status of
`psql` or `sqlite3`, which live through Ctrl-C.

Each app's `commands.go` takes the project's `management.ProjectServices` and
returns `[]management.Command`. The generated `internal/project/commands.go`
registry passes `Services()` in and combines those functions deterministically,
so custom commands work through both `cmd/manage` and the global `godjango`
layer without runtime plugins.

```go
func Commands(services management.ProjectServices) []management.Command {
	return []management.Command{{
		Name:    "importcatalog",
		Summary: "Load the supplier catalog",
		Run: func(ctx context.Context, args []string, streams management.Streams) error {
			db, close, err := services.Database(ctx)
			if err != nil {
				return err
			}
			defer close()
			// Query with Bun.
			return db.Bun().PingContext(ctx)
		},
	}}
}
```

`services.Database` opens the same validated, bounded pool the built-in
commands use. It is lazy like the rest — nothing connects until a command calls
it — and the returned closer must run before the command returns. Without it
every project would re-implement settings loading and pool construction just to
query its own tables.

## Intentional differences from Django

- `makemigration` is singular and scaffolds paired explicit SQL. It does not
  infer schema changes from models.
- Static assets embed into Go binaries; there is no `collectstatic`.
- `dbshell` replaces a Python-style interactive application shell.
- Custom commands are compiled into `cmd/manage`.
- Automatic admin UI is omitted. This is a deliberate 2026 tradeoff, not a
  claim that admin workflows are unnecessary: coding agents can now generate
  interactive apps and internal tools, and OpenAI reports building an internal
  product with agent-written application logic, tests, documentation, and
  tooling in roughly one-tenth the estimated manual time. GoDjangGo therefore
  spends its framework budget on reusable auth, permission, validation,
  routing, and persistence primitives, leaving each admin page
  application-specific. Sources: [Codex for every role, tool, and
  workflow](https://openai.com/index/codex-for-every-role-tool-workflow/) and
  [Harness engineering: leveraging Codex in an agent-first
  world](https://openai.com/index/harness-engineering/).
