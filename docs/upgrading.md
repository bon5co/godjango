# Upgrading to v1.0.0

What a project built on an earlier commit of GoDjangGo notices, and what to do
about it. Start with the version:

```bash
go install github.com/bon5co/godjango/cmd/godjango@latest
cd bookshelf
go get github.com/bon5co/godjango@v1.0.0
go mod tidy
godjango check
godjango migrate
```

GoDjangGo v1.0.0 asks for Go 1.26.12 or newer, and `go get` moves the `go`
line of the project's `go.mod` up to it. A CI job or a Dockerfile that pins an
older Go needs the newer one.

Upgrading changes the framework, not the files `startproject` wrote. Entries
that say "your `cmd/server/main.go`" are about those files.

## Accounts and sign-in

### Public sign-up is on

Upgrading can open public sign-up: `/accounts/signup/` is one of the routes of
`web.AuthHandlers`, so a server that already calls `Routes` starts to serve it,
and anybody can create an account. To keep it closed, set `DisableSignup` where
your `cmd/server/main.go` builds the handlers (or in `web.Site`, see
[web.Main](#webmain)):

```go
authHandlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
	Backend:       manager,
	SessionSecret: sessionSecret,
	ResetTokens: auth.ResetTokenGenerator{
		Secret:  resetSecret,
		Timeout: 24 * time.Hour,
	},
	SendReset:     sendReset,
	DisableSignup: true,
})
```

The page then answers 404 and the login page has no "Sign up" link.

### User ids are UUIDs

`auth.BunStore.UserByID` takes a UUID and nothing else: written as
8-4-4-4-12, that in `{}` or behind `urn:uuid:`, or as 32 hex digits. On
PostgreSQL an id is a `uuid` column, so nothing changes there. On SQLite it is
text, and a project that stored ids of its own with `InsertUser` or with SQL is
affected in one of two ways:

* An id that is no UUID, such as `user-1` or `42`: such a user signs in with
  name and password and is signed out again by the next request, with no error
  and no log line. Their password reset link answers `invalid_reset`, and
  `orgs.Store` treats their id like one that does not exist.
* A UUID in another spelling than 8-4-4-4-12 in lower case, such as one in
  capitals: such a user signs in and has no organizations, with no error, until
  the statements below are run. `orgs.Store` asks for the lower-case form, and
  SQLite compares text byte for byte.

Move each of them. A UUID in another spelling keeps its value and is written as
8-4-4-4-12 in lower case; every other id gets a new UUID. Stop the server, copy
the database file, put the statements below into `move-user-ids.sql` and run
`sqlite3 bookshelf.db < move-user-ids.sql`. Before that, add one `UPDATE` like
the others for every column of your own tables that holds a user's id, and in a
project without organizations leave the `orgs_` statements out.

```sql
.bail on
PRAGMA foreign_keys = ON;
BEGIN IMMEDIATE;
PRAGMA defer_foreign_keys = ON;

CREATE TEMP TABLE new_user_ids (old text PRIMARY KEY, new text NOT NULL);
INSERT INTO new_user_ids
SELECT id, uuid FROM (
    SELECT id, lower(CASE
        WHEN id GLOB '{*}' THEN substr(id, 2, length(id) - 2)
        WHEN lower(substr(id, 1, 9)) = 'urn:uuid:' THEN substr(id, 10)
        WHEN length(id) = 32 THEN substr(id, 1, 8) || '-' || substr(id, 9, 4) || '-' ||
            substr(id, 13, 4) || '-' || substr(id, 17, 4) || '-' || substr(id, 21)
        ELSE id
    END) AS uuid
    FROM auth_users
)
WHERE uuid GLOB replace('########-####-####-####-############', '#', '[0-9a-f]')
    AND id <> uuid;
INSERT INTO new_user_ids
SELECT id, lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' ||
    substr(hex(randomblob(2)), 2) || '-' || substr('89ab', (random() & 3) + 1, 1) ||
    substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)))
FROM auth_users
WHERE id NOT GLOB replace('########-####-####-####-############', '#', '[0-9a-f]')
    AND id NOT IN (SELECT old FROM new_user_ids);

UPDATE auth_users SET id = (SELECT new FROM new_user_ids WHERE old = id)
    WHERE id IN (SELECT old FROM new_user_ids);
UPDATE auth_user_groups SET user_id = (SELECT new FROM new_user_ids WHERE old = user_id)
    WHERE user_id IN (SELECT old FROM new_user_ids);
UPDATE auth_user_permissions SET user_id = (SELECT new FROM new_user_ids WHERE old = user_id)
    WHERE user_id IN (SELECT old FROM new_user_ids);
UPDATE orgs_organizations SET personal_user_id = (SELECT new FROM new_user_ids WHERE old = personal_user_id)
    WHERE personal_user_id IN (SELECT old FROM new_user_ids);
UPDATE orgs_memberships SET user_id = (SELECT new FROM new_user_ids WHERE old = user_id)
    WHERE user_id IN (SELECT old FROM new_user_ids);
UPDATE orgs_invitations SET invited_by_id = (SELECT new FROM new_user_ids WHERE old = invited_by_id)
    WHERE invited_by_id IN (SELECT old FROM new_user_ids);
UPDATE orgs_invitations SET accepted_by_id = (SELECT new FROM new_user_ids WHERE old = accepted_by_id)
    WHERE accepted_by_id IN (SELECT old FROM new_user_ids);

DROP TABLE new_user_ids;
COMMIT;
```

A column left out that references `auth_users(id)` makes `COMMIT` fail with
`FOREIGN KEY constraint failed`, and nothing is changed. A column without a
reference is not checked. The moved users sign in again: their sessions and the
reset links sent before name the old id.

Two users whose ids spell one UUID make the statements stop with
`UNIQUE constraint failed: auth_users.id`, and nothing is changed. Give one of
them, not the one that is already written in lower case, a UUID of its own: add
`UPDATE new_user_ids SET new = '...' WHERE old = '...';` after the two
`INSERT`s.

### Signing in records last_login

The login and sign-up pages set `auth_users.last_login`, and a password reset
link sent before the last sign-in is refused.

* A custom `web.AuthBackend` keeps working without it. To get the same, give it
  `RecordLogin`, which `*auth.Manager` has:

```go
func (backend Backend) RecordLogin(ctx context.Context, user *auth.User) error {
	return backend.manager.RecordLogin(ctx, user)
}
```

* A `cmd/server/main.go` of your own passes apps a `Login` function that only
  changes the session. Record the login before that:

```go
login := func(request *http.Request, user *auth.User) error {
	if err := manager.RecordLogin(request.Context(), user); err != nil {
		return err
	}
	return auth.Login(web.SessionFromRequest(request), user, sessionSecret)
}
```

  Such a `Login` records on the pool, so it must not run inside a transaction on
  SQLite, where the transaction holds the only connection, and on PostgreSQL it
  does not find a user that the transaction has created. The server of
  `web.Site` does not have that limit: its `Login` records when the session is
  saved.

### Other changes to the account pages

* Sign-out, and signing in as another user, replace the CSRF secret. Code that
  keeps a token across either one has to read the new one.
* The login page trims spaces around the username, as sign-up does. Sign-up
  refuses an email address longer than 254 characters.
* A `next` address with white space at either end, or with a control character
  or a backslash anywhere, leads to `/`. So does one whose host holds anything
  outside ASCII: write an internationalised host in `AllowedHosts` in its
  `xn--` form.
* `/accounts/login`, `/accounts/signup`, `/accounts/password-change` and
  `/accounts/password-reset`, without the final slash, redirect to the page.
  A route an app registered at one of these addresses is replaced.
* A password reset finds the account whatever the case of the ASCII letters of
  the address.
* The domain of an email address that holds U+0130 (`İ`) or U+212A (the Kelvin
  sign) is no longer read as one with a plain `i` or `k`. An account that signed
  up with such a letter is stored with the plain one, and a password reset finds
  it by the address as it is stored.
* `Manager.Authenticate` returns no user and no error for a stored password hash
  it cannot read, like a wrong password, and logs a warning. It used to return
  the error.

## Sessions

The session middleware no longer uses `scs.LoadAndSave`. A request writes its
session only when it changed it, a session that was deleted while a request was
running stays deleted, and the response of a request that changed its session is
held back until the session is saved. See
[sessions and CSRF](http-runtime.md#sessions-and-csrf).

* The response writer a handler gets has no `Unwrap`. Use
  `http.ResponseController` for flushing, deadlines and hijacking.
* A failed save answers 500 `session_unavailable` instead of the handler's
  response.
* `web.SessionFromRequest` returns a nil interface when the request has no
  session, so `session != nil` tells the two apart. `web.Authentication` without
  the session middleware in front of it answers 500.
* `auth.Login` and `auth.Logout` return an error for a nil session. A sign-in on
  a request without a session, such as one under a stateless prefix, answers 500
  `session_unavailable` and records no login.

### The session store interface

`web.PersistentSessionStore` tells a new session from one that exists, and
`auth.BunStore.SaveSession` is gone:

| Method | Contract |
| --- | --- |
| `CreateSession` | stores a session that does not exist yet |
| `UpdateSession` | replaces data and expiry; `auth.ErrSessionNotFound` when there is no such session |
| `ExtendSession` | moves the expiry only; `auth.ErrSessionNotFound` when there is no such session |
| `DeleteSession` | `auth.ErrSessionNotFound` when there is no such session |

A store of your own implements these. A type that wraps `*auth.BunStore` to
seal or audit the session data overrides them:

```go
type SealedStore struct{ *auth.BunStore }

func (store SealedStore) CreateSession(ctx context.Context, session auth.StoredSession) error {
	session.Data = seal(session.Data)
	return store.BunStore.CreateSession(ctx, session)
}

func (store SealedStore) UpdateSession(ctx context.Context, session auth.StoredSession) error {
	session.Data = seal(session.Data)
	return store.BunStore.UpdateSession(ctx, session)
}
```

**Move every override of `SaveSession` to these methods.** Nothing calls
`SaveSession`. `web.NewSessionStore` returns an error for a store that still has
a method `SaveSession(context.Context, auth.StoredSession) error`: it names the
type, and the server does not start until `CreateSession`, `UpdateSession` and
`ExtendSession` take its place. A wrapper that calls the embedded
`SaveSession` does not compile.

`web.NewSessionStore` sees only the outermost store. A store that is wrapped once
more, by a type that embeds the interface `web.PersistentSessionStore`, is not
looked at, so check those by hand.

## Requests and responses

* Body limits and stateless paths apply only to a clean path. A path with dot
  segments or repeated slashes, such as `//api/books`, is never stateless and
  gets the default body limit, so it now passes the session, CSRF and
  authentication middleware.
* Two `BodyLimits` prefixes that mean the same path, such as `/api` and
  `/api/`, stop the server from starting. Remove one.
* `HEAD` is answered wherever `GET` is, by running the `GET` handler. A route
  registered for `HEAD` keeps its own handler.
* `X-Forwarded-For` is read from the right and only as far as the client.
  Entries with a port are read.
* `web.Recover` cuts a response off when a handler panics after it started, and
  removes the headers of the page that was not sent from a 500.

### Boosted requests get the whole page

`view.Render` sends the whole document to a boosted request and to a history
restore, and the content alone only to a request that swaps it into a part of the
page. A handler that chooses the content itself has to ask the same question,
with `view.WantsFragment` instead of `view.IsHTMX`:

```go
content := books.Page(items)
if view.WantsFragment(request) {
	content = books.List(items)
}
```

### Asset addresses carry a hash

The layout links the framework's files under addresses such as
`/static/godjango/<hash>/godjango.css`, cached for good. The addresses without
the hash still answer, but now ask to be revalidated on every use. A head of your
own links `view.AssetURL`:

```go
stylesheet := view.AssetURL("godjango.css")
script := view.AssetURL("htmx-2.0.9.min.js")
```

`view.Link`, `view.LinkWithNote` and `view.Pagination` put only `http`,
`https`, `mailto`, `tel` and relative addresses into `href`.

## web.Main

A project may keep its `cmd/server/main.go`. Moving to `web.Main` hands the
assembly of the server to the framework, so that later releases change it:

```go
package main

import (
	"os"

	"github.com/bon5co/godjango/web"

	configuredproject "bookshelf/internal/project"
)

func main() {
	os.Exit(web.Main(configuredproject.Site))
}
```

What is decided per project goes into `internal/project/site.go`. It uses the
functions a generated `settings.go` already has. A SQLite project writes
`database.DefaultSQLiteConfig` in place of `database.DefaultConfig`, as its
`main.go` does:

```go
package project

import (
	"context"
	"errors"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/web"
)

// Site is this project's server.
func Site() (web.Site, error) {
	settings, err := LoadRuntimeSettings()
	if err != nil {
		return web.Site{}, err
	}
	configured, err := Configure()
	if err != nil {
		return web.Site{}, err
	}
	return web.Site{
		Project:          configured,
		Database:         database.DefaultConfig(settings.DatabaseURL.Reveal()),
		AuthStoreOptions: AuthStoreOptions(),
		Secret:           settings.SessionSecret.Reveal(),
		Port:             settings.Port,
		Sessions:         SessionSettings(settings),
		CSRF:             CSRFSettings(settings),
		StatelessPaths:   StatelessPaths(),
		Middleware: func(services web.SiteServices) []web.Middleware {
			return Middleware(settings, services)
		},
		DisableSignup: false,
		SendReset: func(context.Context, web.ResetMessage) error {
			return errors.New("password reset delivery is not configured")
		},
	}, nil
}

// AuthStoreOptions are what every auth store of this project is built with.
func AuthStoreOptions() []auth.StoreOption { return nil }
```

Then change the files around it:

1. In `settings.go`, replace the `HTTPServices` struct with
   `type HTTPServices = web.SiteServices`.
2. **Give `PORT` the default 0.** `web.Site` listens on every interface when
   the port is set, and a default of 8000 counts as set:

```go fragment
env.Optional("PORT", &settings.Port, 0),
```

3. `runserver` in `services.go` must not turn that 0 into an address. Use this
   for `RunServer`, and drop the `fmt` import, which nothing else there uses:

```go
runServer := func(ctx context.Context, args []string, streams management.Streams) error {
	settings, err := LoadRuntimeSettings()
	if err != nil {
		return err
	}
	return management.RunDevelopmentServer(ctx, settings.Port, args, streams)
}
```

4. To start the compiled server without the source tree, load the settings from
   `management.SettingsDirectory()` where `settings.go` calls
   `management.DiscoverProject(".")`:

```go
directory, err := management.SettingsDirectory()
```

With organizations, `AuthStoreOptions` returns
`auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())`, `services.go`
builds its auth store with the same options. `Routes` of the site serves the
organization pages: declare this function in `Site`, after `Configure` has
returned `configured`, and set `Routes: routes`:

```go
routes := func(router chi.Router, services web.RuntimeServices) error {
	handlers, err := orgs.NewHandlers(orgs.Config{
		Store: orgs.NewStore(services.Database),
		Roles: OrganizationRoles(),
		SendInvitation: func(ctx context.Context, message orgs.InvitationMessage) error {
			slog.InfoContext(ctx, "invitation created",
				"organization", message.Organization.Slug,
				"email", message.Email,
				"url", message.URL)
			return nil
		},
	})
	if err != nil {
		return err
	}
	handlers.Routes(router, configured, services)
	return nil
}
```

The session and password reset keys are derived from `SESSION_SECRET` as a
generated `main.go` derives them, so signed-in users stay signed in.

## Commands

### Exit statuses

| Status | Meaning |
| --- | --- |
| 0 | success |
| 1 | the command failed |
| 2 | wrong usage: unknown command or flag, wrong number of arguments, invalid name |
| 130 | cancelled (SIGTERM 143, SIGHUP 129, SIGQUIT 131) |

A project command that returns a plain error exits with 1; it used to exit
with 2. A command that means another status returns it:

```go
failure := &management.ExitError{Code: management.ExitUsage, Err: errors.New("usage: importcatalog <file>")}
```

A command that runs in the manager (`migrate`, your own commands) has its context
cancelled on Ctrl-C, SIGTERM and SIGHUP, and has to return when it is. A second
signal, more than a second later, ends the process.

`godjango test -v`, and any other call with flags only, tests `./...`.

`runserver` takes an address and no flags: any other argument that starts with
`-` is wrong usage, also for a `RunServer` of your own.

The password-reset page hands `UsersByEmail` of your backend the address as it
was typed; it no longer lower-cases the domain first. `auth.Manager` finds the
address either way.

`godjango startapp` no longer writes `apps.go` and `commands.go` anew: it adds
the app and keeps what you wrote there. It refuses names a project cannot build
with, among them `internal`, `auth` and the name of an app you already register.

## Configuration

### A dollar sign in .env is a dollar sign

No value is built from another one any more. Write the whole value where a
`.env` file used `${HOST}` or `$HOST`. A backslash in front of a dollar sign is
still dropped in unquoted and double-quoted values.

### An empty required value stops the start

A required variable that is set to nothing, or to white space, fails like a
missing one: `NAME is required: it is set but empty`. Set it, or remove the
declaration.

## Databases

### SQLite addresses are literal

In `sqlite:PATH` the path is the name of the file, character for character:
`%20` and `#` are no longer decoded. If the address had them encoded, write the
name of the file as it is on disk, or use a `file:` URI, which keeps SQLite's
rules. Options follow a `?` as `name=value` pairs.

A transaction takes the write lock when it begins and waits for another process
to release it. That is also true of a transaction that only reads;
`?_txlock=deferred` gives the previous behaviour.

In a transaction that SQLite ended by itself, for example because a write was
interrupted, every later statement fails, `COMMIT` included.

### Migrations on SQLite run with foreign keys off

Rebuilding a table keeps the rows of its child tables. In exchange, `ON DELETE`
and `ON UPDATE` actions do not run inside a migration: a migration that deletes
parent rows deletes the child rows itself. A migration that leaves more foreign
key violations than it found fails and stays pending.

On both databases the row that records a migration is written in the migration's
own transaction, and `Rollback` refuses a group that holds a migration the build
does not have. See [migrations](migrations.md).

### The PostgreSQL query mode

Without `default_query_exec_mode` in the address, connections use
`pgx.QueryExecModeExec`, which works behind a transaction pooler. Bun queries
are not affected. Code that queries `db.Pool()` must tell PostgreSQL the type of
an argument pgx cannot infer from its Go type, such as a map or a `[]byte` meant
for a `json` column: pass a string, or cast in the SQL. Without a pooler the
address can name `default_query_exec_mode=cache_statement` to get the previous
mode back.

### Bun counts in int64

Since Bun 1.3.0 `Count` and `ScanAndCount` return `int64`, and `Limit` and
`Offset` take `int64`:

```go
pageSize := 20
total, err := db.NewSelect().Table("auth_users").Count(ctx) // total is an int64
query := db.NewSelect().Table("auth_users").Limit(int64(pageSize)).Offset(int64(2 * pageSize))
```

### A NUL byte in a string fails the query

Bun used to drop a NUL byte from a string it writes into a query. Since 1.3.0
the query fails, on PostgreSQL with a syntax error, so a handler that passes on
what a caller sent answers 500 where it answered before. The framework's own
pages and `web.NewForm` refuse such input. Check what you read yourself, from
the query string, a form or a JSON body:

```go
if strings.IndexByte(title, 0) >= 0 {
	web.WriteError(response, request, http.StatusUnprocessableEntity, "invalid_title")
	return
}
```

## Organizations

`godjango migrate` applies a new migration of `orgs`: the database refuses to
delete a user who is the last active owner of an organization other than their
own personal one. Code that deletes users handles the refusal with
`orgs.IsLastOwner(err)`. The same rule counts only active owners when a member
is demoted, removed or leaves.

Register the command that names a new owner, in
`internal/project/commands.go`:

```go
registered = append(registered, orgs.Commands(Services())...)
```

```bash
godjango setorgowner acme alice
```

* `orgs.Where` on a select replaces the table source of the model. It fails on a
  query that has its own `ModelTableExpr`, `GROUP BY` has to name every selected
  column, and `rowid` or `ctid` are not available through it.
* An update or delete scoped with `orgs.Where` fails when one of its conditions
  is joined with `OR` outside a group. Put such conditions in `orgs.WhereGroup`:

```go
_, err := db.NewDelete().Model((*Book)(nil)).
	ApplyQueryBuilder(orgs.WhereGroup(current.Organization, func(books bun.QueryBuilder) bun.QueryBuilder {
		return books.Where("title = ?", title).WhereOr("author = ?", author)
	})).
	Exec(ctx)
```

* An invitation of a deactivated user is not usable.
* A test that submits a form with `orgstest` sends what a browser sends:
  selected options, textareas, only the checked boxes and the first submit
  button.
