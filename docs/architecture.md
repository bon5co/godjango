# Architecture

## Product line

GoDjangGo adopts Django's cohesive, batteries-included developer experience
without attempting Python source compatibility.

The framework owns stable public APIs and composes mature libraries underneath:

- `net/http` for HTTP and middleware
- Bun for models, queries, transactions, and migration execution
- templ for type-safe full pages and fragments
- HTMX for server-owned interactions
- Alpine.js for transient browser-only state

Automatic admin is intentionally outside scope. In 2026, LLM-assisted code
generation makes application-specific admin pages inexpensive, while a generic
runtime admin would add substantial model-metadata, form-generation, and
customization machinery. GoDjangGo invests in the reusable user, permission,
validation, routing, and data primitives those generated pages need instead.
The complete user system remains inside scope.

## User-system boundary

The `auth` package owns:

- default Bun user, group, and permission models
- username and email normalization
- Django-compatible PBKDF2 password hashes, with a report of those made with
  fewer iterations
- inactive-user policy
- direct and group permissions
- anonymous-user behavior
- session login, logout, rotation, and invalidation
- password reset tokens

The `web` package owns the login, signup, password-change and password-reset
pages and the request authentication and authorization middleware. The
`createsuperuser` and `changepassword` commands are part of `management`.

The package exposes behavior, not Bun internals. Applications may replace
the authentication backend (`web.AuthBackend`), and the default Bun-backed
system works without configuration beyond a database connection and secret key.

## Frontend ownership

- templ renders every full page and HTMX fragment.
- HTMX owns requests, validation swaps, pagination, and server state.
- Alpine owns dropdowns, disclosure, tabs, and modal visibility.
- A value must not have competing HTMX and Alpine sources of truth.
- Framework assets are version-pinned and embedded in the Go binary.
