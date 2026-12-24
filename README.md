# GoDjangGo

Django-inspired, batteries-included web framework for idiomatic Go.

GoDjangGo keeps Django's developer experience (a project and app layout, a
management CLI, settings, migrations and a complete user system) and builds it
on mature Go libraries instead of reimplementing them:

- Go `net/http` with Chi routing
- Bun over PostgreSQL (pgxpool) or pure-Go SQLite
- templ for type-safe pages and fragments
- HTMX for server-owned interactions
- Alpine.js (CSP build) for transient browser state

There is no automatic admin. That is deliberate, see
[architecture](docs/architecture.md).

## Quickstart

Requires Go 1.26.12 or newer.

```bash
go install github.com/bon5co/godjango/cmd/godjango@latest

godjango startproject --db sqlite bookshelf
cd bookshelf

export SESSION_SECRET="$(openssl rand -hex 32)"
godjango migrate
godjango createsuperuser --username root --email root@example.com
godjango runserver
```

Then open <http://127.0.0.1:8000/accounts/login/>. Anybody can create an account
at `/accounts/signup/` until the project sets `DisableSignup` in
`internal/project/site.go`. A SQLite project stores its
data in `./db.sqlite` by default. Leave out `--db sqlite` to create a
PostgreSQL project, which requires `DATABASE_URL`.

Add `--orgs` (`godjango startproject --db sqlite --orgs bookshelf`) for a
project with organizations: every user gets a personal organization, and pages
live under `/o/{slug}/`. See [organizations](docs/organizations.md).

`startproject` pins the framework version it was installed at, so install from
a module path and version. A local `go build` reports `(devel)`, and
`startproject` refuses it.

## Project layout

A generated project contains:

- `.godjango` marks the project root. Every project command walks up to it.
- `cmd/manage` is the compiled, project-local manager that `godjango` builds and
  runs.
- `internal/project/settings.go` holds the middleware chain, stateless paths,
  session and CSRF cookies and the body limit, like Django's `settings.py`.
  `RuntimeSettings` at the bottom lists the per-deployment values:
  `DATABASE_URL`, `SESSION_SECRET`, `DEBUG`, `PORT` and
  `TRUST_PROXY_HEADERS`.
- `internal/project/site.go` describes the server to the framework: `cmd/server`
  hands it to `web.Main`.
- `internal/project/home.go` is the page at `/` of a project without
  organizations.
- `internal/project/apps.go` and `commands.go` are the explicit app and
  command registries. There is no package scanning or `init` registration.
- `apps/` holds the applications created with `godjango startapp`.

## Management commands

```bash
godjango startapp library
godjango check
godjango makemigration create_books --app library
godjango migrate
godjango migrationstatus
godjango createsuperuser
godjango changepassword root
godjango dbshell
godjango runserver
godjango test
```

`godjango test` runs exactly `go test ./...`, and adds `./...` to flags given
without a package. It opens no database and enables no build tags. See [management CLI](docs/management-cli.md).

## Documentation

| Topic | Document |
| --- | --- |
| Moving a project to v1.0.0 | [upgrading](docs/upgrading.md) |
| Product scope and boundaries | [architecture](docs/architecture.md) |
| Typed environment declarations and `.env` | [environment](docs/environment.md) |
| Settings file and app registry | [projects](docs/projects.md) |
| PostgreSQL and SQLite connections, pools, transactions | [database](docs/database.md) |
| Paired, transactional SQL migrations | [migrations](docs/migrations.md) |
| Users, groups, permissions and sessions storage | [auth persistence](docs/auth-persistence.md) |
| Routing, middleware, sessions, CSRF, auth flows, proxies, body limits | [HTTP runtime](docs/http-runtime.md) |
| templ views, HTMX fragments, assets, stylesheets, scripts, head metadata | [views](docs/views.md) |
| Management CLI | [management CLI](docs/management-cli.md) |
| Organizations: personal organizations, roles, invitations, `/o/{slug}/` routes | [organizations](docs/organizations.md) |
| Django auth tests ported as contracts | [auth test port](docs/django-auth-test-port.md) |
| Browser E2E of a generated project | [E2E plan](docs/user-system-e2e-plan.md) |
| CI gates | [continuous integration](docs/ci.md) |

## Developing the framework

Behaviour is specified first by tests, many of them ported from Django
upstream.

```bash
go test ./...                                   # unit and contract tests
go test -tags=sqlite_integration ./...          # SQLite integration
GODJANGO_TEST_DATABASE_URL=postgres://... \
  go test -tags=integration ./...               # PostgreSQL integration
```

The browser suite lives in its own module, `e2e/`, so its chromedp dependency
never reaches the framework's `go.mod`. It builds a fresh project, migrates an
isolated PostgreSQL schema and drives the production binary through headed
Chromium:

```bash
cd e2e
GODJANGO_TEST_DATABASE_URL=postgres://... go test -tags=e2e -count=1 ./...
```

Every gate CI runs is also available locally through `scripts/ci.sh <gate>`.
See [continuous integration](docs/ci.md).

## Licence

<!-- RULING(Handler 2026-12-23): MIT, Copyright (c) 2026 bon5.co -->

GoDjangGo is released under the [MIT licence](LICENSE).

Third-party notices: [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
