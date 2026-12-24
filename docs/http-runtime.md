# HTTP runtime

GoDjangGo's HTTP layer stays on `net/http`. It uses two mature, narrow
libraries: Chi for explicit route and middleware composition, and SCS for
session lifecycle. Bun remains behind the auth/session persistence boundary.

A project that moves from an earlier version reads
[Upgrading to v1.0.0](upgrading.md).

Generated applications compile this stack into `cmd/server`. Startup loads the
complete typed runtime environment before opening a listener:

- `DATABASE_URL`: required secret
- `SESSION_SECRET`: required secret
- `DEBUG`: optional, default `false`
- `PORT`: optional. Not set, the server listens on `127.0.0.1:8000`; set, it
  listens on that port on every interface
- `TRUST_PROXY_HEADERS`: optional, default `false`

Database-only management commands load only `DATABASE_URL`; they do not require
HTTP settings. `godjango test` loads neither.

## Middleware

Generated servers declare middleware in source, in this order:

| Order | Middleware | Responsibility |
| --- | --- | --- |
| 1 | trusted proxy | Resolve the client's real address and scheme, or refuse to |
| 2 | request ID | Preserve a valid edge ID or generate 128 random bits |
| 3 | recovery | Convert panics to a structured error without leaking values ([panics](#errors-panics-and-logs)) |
| 4 | secure headers | CSP, HSTS in HTTPS mode, frame/content/referrer policy |
| 5 | body limit | Reject declared and streaming bodies over 1 MiB |
| 6 | sessions | Load/save an opaque SCS token through the database |
| 7 | CSRF | Masked synchronizer token, same-origin validation, secure cookie |
| 8 | authentication | Load and validate the session user and auth hash |

Middleware 6, 7 and 8 are wrapped in `StatelessPaths.Exempt` so a deployment
can declare routes that skip all three. See [Stateless paths](#stateless-paths).

## Stateless paths

The stateful part of the chain is not free, and it is not conditional on the
caller wanting it. A request that carries a session cookie has its session
loaded and its user looked up, and CSRF issues a secret to a caller that arrived
without one. With `CSRFConfig.UseSessions` that secret lives in the session, so
an endpoint serving JSON to programs pays a database round trip and stores a
session per request, for state nothing in the request or the response refers to.

Measured on the development VM against a handler that encodes a 16-byte JSON
body, 50 connections for 20 seconds:

| chain | throughput | mean latency | session rows written |
| --- | ---: | ---: | ---: |
| session-stored CSRF secret | 7,042 req/s | 7.09 ms | 140,890 |
| cookie-stored CSRF secret | 29,978 req/s | 1.66 ms | 0 |
| cookie-stored, stateless prefix | 53,728 req/s | 0.93 ms | 0 |
| `net/http` alone, no framework | 93,886 req/s | 0.53 ms | 0 |

Concurrency sweep on the same endpoint and box, six seconds per level. The
load generator shares five cores with the server, so these are a floor:

| connections | stateless JSON | mean | p99 | stateful HTML | mean | p99 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 11,500 req/s | 0.08 ms | 0.14 ms | 8,775 req/s | 0.11 ms | 0.23 ms |
| 4 | 33,186 req/s | 0.12 ms | 0.71 ms | 24,200 req/s | 0.16 ms | 0.63 ms |
| 16 | 53,748 req/s | 0.30 ms | 2.54 ms | 29,196 req/s | 0.55 ms | 3.59 ms |
| 64 | 55,108 req/s | 1.16 ms | 7.30 ms | 29,999 req/s | 2.13 ms | 13.47 ms |
| 128 | 58,646 req/s | 2.18 ms | 14.60 ms | 32,562 req/s | 3.92 ms | 27.79 ms |
| 256 | 62,518 req/s | 4.08 ms | 30.00 ms | — | — | — |

Throughput saturates around sixteen connections, which is the point where five
cores are busy; past it the extra connections buy queueing, not work. Latency
stays proportional to concurrency rather than collapsing, so the chain has no
internal contention worth hunting — the remaining gap to bare `net/http` is
middleware work, not lock waiting.

The row count is the more serious half. Sustained anonymous traffic to a
stateful route no longer grows the session table, because the CSRF secret it
used to create one for now lives in a cookie. What a stateless prefix removes
on top of that is the session load, the CSRF work and the authentication
lookup, none of which a program calling a JSON endpoint asked for.

Declare the exempt prefixes in `internal/project/settings.go`, alongside the
middleware chain they modify:

```go
func StatelessPaths() web.StatelessPaths {
	return web.StatelessPaths{"/static", "/api"}
}
```

They are source rather than an environment variable on purpose. Which paths
skip authentication does not vary between development and production the way a
secret or a proxy in front does — it is a fact about the application's own
routes. It is also a security decision: adding a prefix removes authentication
from those routes, and that belongs in a line that is reviewed, diffed and
tested, not in a deployment setting that can be edited with no record.

A prefix matches a path exactly or at a segment boundary, so `/api` covers
`/api` and `/api/ping` and does not cover `/apiary`. Prefixes are matched
against the path as the router matches it, and only when that path is clean: a
path with dot segments or repeated slashes, such as `/api/../admin` or
`//api/ping`, is never stateless. The server refuses to start on a prefix that is empty, does not begin
at the root, or resolves to `/`, because each of those silently exempts either
nothing or everything.

**A stateless route is an anonymous route.** Skipping the session middleware
also skips authentication, so under a stateless prefix `CurrentUser` reports no
user, `CSRFToken` returns the empty string, and `RequireAuthentication` and
`RequirePermission` refuse the request. That is the intended failure direction —
they fail closed, and `auth.Login` and `auth.Logout` return an error there —
but it means anything a stateless route authorizes has to
travel in the request itself, as a bearer credential the handler checks. A
handler mounted both inside and outside a stateless prefix can tell which chain
it is on with `web.IsStateless`.

A generated project starts with `/static`, because files served from disk
authorize nobody and loading a session for each one is a database read that
changes no byte of the response. Add API prefixes alongside it.

## Reverse proxies

A reverse proxy rewrites the two request facts the security middleware depends
on. The address `net/http` accepts the connection from is the proxy's, and the
scheme it was reached by is plain HTTP whenever the proxy terminated TLS —
`request.TLS` is nil on exactly the deployments that are served over HTTPS. The
proxy restates the originals in `X-Forwarded-For` and `X-Forwarded-Proto`, and
`TrustedProxy` is the single place where an application says whether those
restatements can be believed. Downstream code reads the answer through
`RemoteIP` and `RequestScheme`/`RequestIsHTTPS`, never through the headers.

Trust is off by default, so an unconfigured application believes nothing and
reports the connection it actually accepted. Declare it one of two ways:

- `Networks`: exact `netip.Prefix` values for infrastructure-controlled proxies.
  `X-Forwarded-For` is read from the right, and the first entry outside these
  networks is the client. Entries further left are never looked at, so a
  client-prepended value never wins. An entry is an address, `address:port`,
  `[v6]` or `[v6]:port`. When an entry that has to be read is none of these, or
  every entry is trusted, `RemoteIP` is the address of the peer.
- `TrustAnyPeer`: for platforms that place the application behind their own
  proxy without promising a fixed proxy address, where the guarantee has to be
  topological — nothing but the proxy can open a connection to the port.
  Generated projects wire this to `TRUST_PROXY_HEADERS`. Confirm the guarantee
  on the platform rather than assuming it: a managed proxy in front is not
  enough on its own, because on several platforms the containers of one project
  share a network and can dial each other directly, and on some that network
  spans the whole account.

Trust is one decision, not two. Both the address and the scheme come from the
same peer, and there is no coherent position from which its word on one is worth
more than its word on the other — so turning trust on for the scheme accepts
`X-Forwarded-For` for `RemoteIP` as well.

`TrustedProxy` has to run ahead of every middleware that asks, which is why the
generated chain places it first. A request that reaches a caller without passing
through it is reported as plaintext.

Getting it wrong fails in one direction or the other. Left off behind a
TLS-terminating proxy, every POST is rejected with 403 `csrf_failed`, because
the browser sends an `https` `Origin` to a server that believes it is serving
`http`, and the login redirect check stops requiring HTTPS of a `?next=` target.
Turned on for a port that is reachable directly from the internet, any client
can name its own address and scheme: `RemoteIP` returns whatever the caller
typed, poisoning rate limits, audit logs and IP allowlists.

`X-Forwarded-Proto` is safe to rely on for origin validation in a way that a
general request header is not: it is not CORS-safelisted, so a cross-origin
script cannot make a browser send it and cannot forge a matching origin.

Both forwarding headers are read across every line the request carries, nearest
hop last, and the nearest hop's entry is the one believed. A proxy that adds to
a header rather than replacing it leaves the client's own value in front of its
own, and reading that would let a prepended value decide the answer.

### Adding the proxy middleware to an older project

A project scaffolded before this middleware existed keeps working over plain
HTTP and keeps failing behind a TLS-terminating proxy until it is wired up. Add
`TrustProxyHeaders` to `RuntimeSettings` and `env.Optional("TRUST_PROXY_HEADERS",
&settings.TrustProxyHeaders, false)` to its schema in
`internal/project/settings.go`, put `web.TrustedProxy(web.TrustedProxyConfig{
TrustAnyPeer: settings.TrustProxyHeaders})` first in the middleware list in
`cmd/server/main.go`, and set `TRUST_PROXY_HEADERS=true` in the deployment
environment. New projects get all three from the scaffold.

Applications implement `Routes(chi.Router)` or `RoutesWithServices`
explicitly. The project registry invokes route providers in declared app order.
`HEAD` is answered wherever `GET` is, with the same status and headers and no
body; a route registered for `HEAD` keeps its own handler. A `HEAD` request
runs the `GET` handler to its end, so a route that streams without end registers
its own `HEAD` handler. Authorization uses
`RequireAuthentication` and `RequirePermission`; direct, group, inactive, and
superuser behavior comes from the auth domain backend.

## Where the CSRF secret lives

The secret behind the masked token is kept in the CSRF cookie by default, and
in server-side session storage only when `CSRFConfig.UseSessions` is set. This
is Django's default too, and the reason is cost: a secret that lives in the
session has to exist before a form can be rendered, so the first anonymous
request to any page creates a session and writes a row. Anonymous traffic then
grows the session table without bound, for state no caller ever uses. Measured
here, twenty seconds of load against one JSON endpoint wrote 140,890 session
rows and 55 MB.

Both modes mask the secret per response and validate by unmasking it in
constant time, and both refuse an unsafe request whose `Origin` does not match.
The cookie mode leans on that `Origin` check for the one thing a plain
double-submit cookie cannot do on its own: a sibling host that can write
cookies for the parent domain can plant a secret, but it cannot make a browser
send a matching `Origin`. An application that shares a registrable domain with
hosts it does not control, and terminates its own TLS, should set
`UseSessions` and pay for the storage.

Sessions are still created the moment one is needed — at login — and still
rotate on login, logout and password change, which rotates the CSRF secret in
both modes.

## Sessions and CSRF

Session cookies are `HttpOnly`, default to `SameSite=Lax`, and can be marked
`Secure`. SCS tokens are hashed before storage, so the database never contains
the bearer token held by the browser. Signing in, changing the password and a
change of user rotate the session token; logout destroys the row and expires the
cookie. Password-hash changes invalidate any other existing session on its next
request.

### When a session is written

SCS supplies the token, its hash, the encoding of the values and the cookie.
When and how a session is written is decided by `web.Sessions`:

- A request that did not change its session writes nothing before its handler
  has returned. With an idle timeout the expiry is then moved, without rewriting
  the data; a failure of that is logged and does not affect the response. A
  request without a session, or whose cookie names none, that changes nothing
  writes nothing and gets no cookie.
- A request that changed its session has it saved before the first byte of the
  response reaches the client. Until then the response is held in memory: until
  the handler returns, flushes, or has written more than 1 MiB. Storing the value that is
  already there is no change.
- On SQLite the save needs the database's only connection. A request that
  changed its session and then sends more than 1 MiB, or flushes, while it holds
  that connection (rows it is still reading, or an open transaction) waits 5
  seconds for it and answers `500` `session_unavailable`. Change the session
  after the rows are closed, or read the rows first.
- A session changed after the response has started is saved when the handler
  returns, if the client already holds its cookie. A new or renewed token cannot
  reach the client any more: nothing is stored and a warning is logged. Change
  the session before writing the response.
- When the save fails, the answer is `500` `session_unavailable` with nothing of
  the handler's response and no session cookie, and later writes of the handler
  return an error. The cause is logged with the request ID.
- Every write has its own deadline of 5 seconds and does not end when the client
  goes away.
- `Cycle` and `Flush` do not touch the database when they are called, so
  `auth.Login` and `auth.Logout` work inside `database.RunInTx` on SQLite.
- A session that was deleted (sign-out, another user signing in, a changed
  password, a sweep) is not written again by a request that was already running.
  The request's change is dropped and its response is sent without a session
  cookie. Only what the request put after its own `Cycle` or `Flush`, a sign-in
  included, becomes a session of its own.
- A response carries at most one session cookie. With
  `SessionConfig.Persistent` it expires with the session's lifetime; the idle
  timeout is enforced by the server.

The response writer a handler gets implements `http.Flusher`, and for
`http.ResponseController` also `Hijack`, the read and write deadlines and full
duplex. It has no `Unwrap`. `Hijack` saves a changed session first; a new or
renewed token cannot reach the client on a hijacked connection, so nothing is
stored and a warning is logged.

`web.NewSessions` takes any `scs.Store`. With a store other than
`*web.SessionStore` the middleware looks for a stored session before it writes
it, and a delete that falls between the two is undone.

### The session store

`web.SessionStore` keeps sessions in a `web.PersistentSessionStore`, which
`*auth.BunStore` implements:

```go
type PersistentSessionStore interface {
	// StoredSession returns the session, or auth.ErrSessionNotFound.
	StoredSession(ctx context.Context, key string) (auth.StoredSession, error)
	// CreateSession stores a session that does not exist yet.
	CreateSession(ctx context.Context, session auth.StoredSession) error
	// UpdateSession replaces the data and the expiry of a session that still
	// exists, and returns auth.ErrSessionNotFound when it does not.
	UpdateSession(ctx context.Context, session auth.StoredSession) error
	// ExtendSession moves the expiry of a session that still exists, and
	// returns auth.ErrSessionNotFound when it does not.
	ExtendSession(ctx context.Context, key string, expiresAt time.Time) error
	// DeleteSession removes the session and returns auth.ErrSessionNotFound
	// when it does not exist.
	DeleteSession(ctx context.Context, key string) error
}
```

`SessionStore` keeps the methods of an `scs.Store`, where `Commit` updates a
session or creates it, and adds `CreateCtx`, `UpdateCtx` and `ExtendCtx`.

`web.NewSessionStore` returns an error for a store that has a method
`SaveSession(context.Context, auth.StoredSession) error`. Nothing calls it:
`CreateSession`, `UpdateSession` and `ExtendSession` are the writes.

### CSRF

The secret is in the CSRF cookie, or in the session with
`CSRFConfig.UseSessions` (see above). Each exposed token has a new random mask,
and validation compares the recovered secret in constant time. Unsafe methods
accept the `X-CSRF-Token` header or the `csrf_token` field of a urlencoded or
multipart form; a file part of that name does not count. A request that sends
the header is not parsed, so its handler can stream the parts. A multipart form
without the header is parsed with at most 1 MiB of files in memory, the rest in
temporary files that are removed when the request ends. A form over the body
limit is `413` `body_too_large`, a malformed one `400` `invalid_form`.

A supplied `Origin` must exactly match the host and the client's scheme, which
behind a trusted proxy is the forwarded one rather than the connection's.

Signing in and changing the password rotate both the session token and the CSRF
secret. Signing out and signing in as another user replace the secret too, so a
token issued before is refused. With `UseSessions`, signing out removes the
session, and a new secret is made only when the same response asks for a token.

## User flows

The built-in routes provide:

- login with generic credential errors and safe redirect validation;
- signup (see [Signup](#signup));
- POST-only, CSRF-protected logout;
- authenticated password change with old-password verification;
- password-reset request with identical public behavior for present and absent
  email addresses, matched without regard to the case of ASCII letters, with the
  address handed to the backend as it was typed, without the spaces around it;
- expiring reset confirmation whose token becomes invalid after a password
  change or a later sign-in.

The login page trims spaces around the username and takes the password as typed.
A refused sign-in costs one password hash whether the account exists or not, has
no usable password, or holds a hash that cannot be read; the last is logged.
Signing in on the login or signup page records `auth_users.last_login`; if that
fails, nobody is signed in and the answer is `500` `auth_unavailable`. A custom
`web.AuthBackend` records it when it has
`RecordLogin(context.Context, *auth.User) error`, as `*auth.Manager` does.

A `next` address is followed when `web.IsSafeRedirect` accepts it: a path of
this site, or an address on the request's host or an allowed host. White space
at either end, a control character or a backslash is refused. Of a host only the
case of ASCII letters is ignored, and a target whose host holds anything outside
ASCII, raw or percent-encoded, is refused. Write an internationalised host, in
an allowed host or as the request has it, in its `xn--` form, such as
`xn--bcher-kva.example`; a target in that form matches it. Otherwise the target
is `/`. The login, signup, password-change and password-reset addresses
without their final slash redirect to the page and keep the query.

Authentication HTML uses the shared templ/HTMX presentation layer documented in
[views](views.md).

Apps that only need a router implement `Routes(chi.Router)`. Apps that need the
server-owned database or auth services implement
`RoutesWithServices(chi.Router, web.RuntimeServices)` instead. The explicit
service value supplies the open database, user manager, auth store, and a
session-safe `Login` function. Apps must not close server-owned services.

`Login` changes the session at once. The time of the login is that of the call:
`user.LastLogin` holds it when `Login` returns and it is what gets stored, so a
token made from `user` afterwards stays valid. A token made after a `Login`
that is not recorded is refused.

The login is recorded (`last_login`) when the session is saved, before its first write and with a deadline of 5 seconds,
so `Login` works inside `database.RunInTx`, also for a user that the
transaction creates. When the record fails, the save has failed: the answer is
`500` `session_unavailable` and nobody is signed in. Nothing is recorded when
the session is not stored, or when `Flush` or another `Login` came after. A
`Login` of who is signed in already changes no value: the login is recorded and
the stored session is not rewritten.

The generated `/healthz` endpoint sits outside session, CSRF, and authentication
middleware. Readiness probes therefore do not create cookies or database rows.
Values redisplayed in forms are HTML-escaped. `Form` provides typed validation,
stable field/non-field errors, and defensive copies. A null character in any
submitted field is a form error (`Null characters are not allowed.`), as in
Django's `CharField`: no text column stores one, and a query that carries one
fails.

Generated projects must replace the default password-reset sender, which
returns a configuration error. Delivery failures are logged internally while
the public reset response remains enumeration-safe.

## Signup

Every generated project serves `GET` and `POST /accounts/signup/` from
`web.AuthHandlers.Routes`, next to login, unless
`AuthHandlerConfig.DisableSignup` (`Site.DisableSignup`) is set: then the page
answers `404` and the login page does not link to it. The page is titled `Sign up` and
has the fields `username` (Username), `email` (Email address), `password1`
(Password), `password2` (Confirm password) and a hidden `next`, with the
submit label `Sign up`.

A valid POST creates an active, non-staff, non-superuser user through
`auth.Manager.CreateUser`, signs the user in exactly as login does (the session
is cycled, so the pre-login session id is never reused) and redirects `303` to
`next` when `web.IsSafeRedirect` accepts it, otherwise to `/`. An HTMX request
gets `204` with `HX-Redirect` instead. A signed-in visitor who requests the
page, or posts to it, is redirected `303` to `/` and no user is created.

Invalid input re-renders the form with `422` and keeps the entered username and
email; a password is never written back into the page.

| Rule | Message (on the field named) |
| --- | --- |
| any field empty or blank | `This field is required.` (that field) |
| username over 150 characters, or a character outside letters, digits and `@ . + - _` (Unicode letters and digits are allowed, as in Django's `UnicodeUsernameValidator`) | `Enter a valid username: letters, digits and @/./+/-/_ only.` (`username`) |
| username already exists, compared after NFKC normalisation | `A user with that username already exists.` (`username`) |
| email not a plain address | `Enter a valid email address.` (`email`) |
| email over 254 characters | `Ensure this value has at most 254 characters.` (`email`) |
| password shorter than 8 characters | `Ensure this value has at least 8 characters.` (`password1`) |
| the two passwords differ | `The two password fields did not match.` (`password2`) |

The username is trimmed and NFKC-normalised before it is checked and stored.
Uniqueness is decided by the database, not by a lookup beforehand, so two
simultaneous signups for one name cannot both succeed: the loser's unique
violation, which `auth.Manager.CreateUser` returns from the store, is
recognised on PostgreSQL (SQLSTATE `23505` on the username constraint) and
SQLite (`UNIQUE constraint failed: auth_users.username`) and shown as the
duplicate-username message. A custom `web.AuthBackend` may return
`web.ErrUsernameTaken` for the same effect; any other `CreateUser` error is a
`500`, never a validation message.

`web.AuthBackend` gained `CreateUser(context.Context, auth.CreateUserOptions)
(*auth.User, error)`, which `*auth.Manager` already provides. CSRF applies to
the POST like every other form. The login page links to
`/accounts/signup/` and the signup page links to `/accounts/login/`; both
links carry `?next=` (URL-escaped) when a `next` is present.

## Starting the server

A generated `cmd/server` has one statement, `os.Exit(web.Main(...))`, and the
project describes its server in `internal/project/site.go` as a `web.Site`.
The framework assembles the rest. It checks the site's own values, then the
project (`Project.Check`), then opens the database, then listens; a failure at
one step ends the start before any later step. It listens on the address given
as the only argument, else on `PORT` on every interface when that is set, else
on `127.0.0.1:8000`, and prints `Listening on http://ADDRESS/`.

`web.Site` requires `Project`, `Database.DSN`, `Secret`, `Middleware` and
`SendReset`. `Routes` adds the project's own routes after those of the apps and
the account pages, `RedirectHosts` names other hosts a sign-in may redirect to,
and `Timeouts` changes the server's limits: 5s to read the headers, 30s to read
a request, 30s to write a response, 2m for an idle connection and 10s to finish
open requests at shutdown. A positive value replaces a default, a negative one
switches that timeout off.

`web.Server` is the part that serves. Cancellation stops new work and allows
in-flight requests to finish within the shutdown window; expiry closes the
connections and returns the deadline error.

`godjango runserver` runs `./cmd/server` of the project on the address given,
else on `127.0.0.1` with `PORT`, else on `127.0.0.1:8000`. It never listens on
other interfaces by itself.

Security-sensitive integration tests use isolated real PostgreSQL schemas and
verify login, session rotation, password change, logout, row counts, and usable
password hashes.

## Errors, panics and logs

Every `500` the package writes logs one error record with the request ID, the
error code of the response and the error. A recovered panic logs the value and
the stack. Passwords, session, CSRF and reset tokens and secrets are not logged.

A panic before the response has started is answered with `500`
`internal_error`; the headers that described the page that was not sent, such as
`Location`, `Cache-Control`, `ETag` and every `HX-` header, are removed, while
the security headers and the request ID stay. A panic after the response has
started cuts the response off, so the client does not take it for the whole of
it. `http.ErrAbortHandler` is passed on and not logged.

## Body limits by route family

`BodyLimit(n)` is one number for the whole application, and for most
applications one number is right: a form that can post twenty megabytes is a
denial-of-service surface with no purpose, and 1 MiB is a generous form.

What one number cannot express is an application whose HTML pages want that
ceiling and whose upload endpoint has to accept far more — an image API, a
document importer, an attachment route. Raising the single limit for those
raises it for the login form too. Django has the same shape of setting in
`DATA_UPLOAD_MAX_MEMORY_SIZE` and the same gap, and applications that need a
larger body on one view end up bypassing the check rather than varying it.

`BodyLimits` keeps the check and varies the number. It lives in
`internal/project/settings.go` beside the middleware chain it belongs to,
because which routes may accept a large upload is a fact about the application
rather than a deployment setting:

```go
func RequestBodyLimits() web.BodyLimits {
	return web.BodyLimits{
		Default:  MaxRequestBody,
		ByPrefix: map[string]int64{"/api/uploads": 22 << 20},
	}
}
```

and in the chain:

```go fragment
RequestBodyLimits().Middleware(),
```

Prefixes match exactly or at a segment boundary, the same rule
[stateless paths](#stateless-paths) use, so `/api` covers `/api/uploads` and
does not cover `/apiary`. A path with dot segments or repeated slashes, such as
`/api/uploads/../../admin`, gets the default limit. When two prefixes both match, the longer one wins, so a general `/api` rule can
be narrowed by a specific `/api/uploads` one and map ordering never decides
which applies.

A declared `Content-Length` over the limit is refused before a byte is read; a
body that declares no length is capped by the reader, so a chunked request
cannot walk past the limit either.

`Reject` writes the refusal and is told which limit was exceeded. Left nil it
is the framework's own answer — 413 with the `body_too_large` code, the same one
`BodyLimit` writes. An application serving somebody else's wire contract
supplies its own, because a caller migrating from that contract parses the error
body it already knows:

```go fragment
Reject: func(response http.ResponseWriter, request *http.Request, limit int64) {
	// answer in the contract this application replaces
},
```

`Validate` refuses a configuration that cannot mean what it says — a zero or
negative limit, a prefix that does not start at the root, two prefixes that mean
the same path such as `/api` and `/api/` — and `Middleware`
panics on one rather than serving it, because a limit of zero rejects every
request with a body and looks like an application bug from every angle except
the line that caused it. `LimitFor(path)` answers what applies where, for an
error message or a docs page that has to state the ceiling without restating the
configuration.
