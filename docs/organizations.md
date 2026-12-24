# Organizations

GoDjangGo ships an optional organizations app, `orgs`. A project with
organizations gives every user a personal organization, lets users create more,
invite people into them, and scopes application data to the organization named
in the URL. A project chooses at creation time:

```bash
godjango startproject --orgs bookshelf
godjango startproject --db sqlite --orgs bookshelf
```

A project without `--orgs` carries no trace of any of this: no tables, no
routes, no registered app. `/accounts/signup/` works in both kinds of project.

Rulings behind the design:

- The current organization comes from the URL: `/o/{slug}/...`. There is no
  hidden "active organization" state. (RULING(Handler 2026-12-20))
- Roles are fixed: `owner`, `admin`, `member`. Each has a permission set, and
  the project adds its own permissions to each role. (RULING(Handler 2026-12-20))
- Every user always has a personal organization. No setting turns this off. (RULING(Handler 2026-12-20))
- `godjango startproject` chooses whether a project has organizations. (RULING(Handler 2026-12-20))
- Membership is the only way into an organization. `is_superuser`, `is_staff`
  and global `auth` permissions grant nothing inside `/o/{slug}/`.
- Slugs are immutable after creation, so there are no old-URL redirects.

## What `--orgs` generates

| File | What changes |
| --- | --- |
| `.godjango` | gains the line `orgs=true`. `startapp` reads it. |
| `internal/project/apps.go` | lists `auth.App`, then `orgs.App`, then the project's apps. `startapp` adds to the file and leaves the two first. |
| `internal/project/settings.go` | gains `func OrganizationRoles() orgs.RolePermissions` (empty sets, with a comment on cumulative roles) and `func (Settings) OrganizationRoles()`, which lets `godjango check` read the declaration. |
| `internal/project/site.go` | `AuthStoreOptions` returns `auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())`; `Routes` of the site builds `orgs.NewHandlers` and calls `Routes`. |
| `internal/project/services.go` | builds its auth store with the same options, for `createsuperuser`, `changepassword` and app commands. |
| `internal/project/commands.go` | registers `orgs.Commands`, the `setorgowner` command. |

Every place the generated project builds an auth store carries the hook, so each
new user gets exactly one personal organization whether it was created by the
signup page, `godjango createsuperuser`, or an app calling
`RuntimeServices.Users.CreateUser`. App commands that create users take the
manager from `management.ProjectServices.Auth`, which is built over the same
hooked store.

In a project without `--orgs`, `/` is the project's own home page, in
`internal/project/home.go`; the framework owns that route only when
organizations are on.

### Invitation delivery

The generated server's `SendInvitation` writes the accept link to the log and
returns nil, so invitations work locally without mail:

```text
INFO invitation created organization=acme email=ana@example.com url=/invitations/<token>/
```

It sits in `internal/project/site.go`, with a comment saying where
to plug in real delivery. The function receives an `orgs.InvitationMessage`
(`Organization`, `Email`, `Role`, `InvitedBy`, `URL`); `URL` is the path, so a
real sender prefixes the public origin.

This log line is the one place the raw token is ever written to a log, on
purpose: with no mail configured, the log is the delivery channel, so the person
running the server reads the link there. Treat the server log as holding live
invitation links (anyone who reads one can accept that invitation) until it is
used, revoked or expired. A real sender replaces this function and should not
log the URL. Nothing else logs the token: not the invitation handlers, not the
failure path below, not the pages.

## Data model

One migration, `20261220120000_orgs`, for PostgreSQL and SQLite. All columns are
typed; there is no JSON column. A second migration,
`20261223120000_orgs_keep_an_owner`, adds a trigger on the users table.

| Table | Columns |
| --- | --- |
| `orgs_organizations` | `id`, `name` (1..100), `slug` (unique), `personal_user_id` (nullable, unique, references the user, cascade), `created_at` |
| `orgs_memberships` | `organization_id`, `user_id` (primary key together, both cascade), `role` (check: owner, admin, member), `created_at` |
| `orgs_invitations` | `id`, `organization_id` (cascade), `email`, `role`, `token_hash` (unique, SHA-256 hex), `invited_by_id` (set null with the user), `created_at`, `expires_at`, `accepted_at`, `accepted_by_id` (set null with the user), `revoked_at` |

On PostgreSQL `orgs_organizations` also has `orgs_organizations_slug_pattern_idx`,
an index on `slug` with `text_pattern_ops`. The unique index on `slug` serves a
prefix `LIKE` only in a database whose collation is `C`; this one serves the
`slug = 'base' OR slug LIKE 'base-%'` lookup of slug allocation (S4a) whatever the
collation, so allocating a slug never scans every organization. SQLite has no
such index and needs none: its `LIKE` does not use the unique index on `slug` (that
index is binary, `LIKE` is case-insensitive there), so on SQLite the same lookup is
written as `slug = 'base' OR (slug >= 'base-' AND slug < 'base.')`, a range the
unique index serves. Allocation reads only the matching slugs on both databases.

Deleting a user at the database level removes their personal organization and
their memberships. The database refuses the delete when the user is the last
active owner of another organization, whether or not the user is active
themselves, and nothing is deleted. `orgs.IsLastOwner(err)` reports that refusal
as well as `orgs.ErrLastOwner`. The framework ships no user-deletion feature.

Delete users one per transaction, or retry on `40P01`. On PostgreSQL one
`DELETE` of several users can meet a write of the store on one of them
([transactions and locks](#transactions-and-locks)): PostgreSQL then ends one
side with `40P01`, and nothing of that side is done.

## Roles and permissions

Permissions use `auth.Permission` in `"app.codename"` form. The built-in ones
are fixed:

| Permission | member | admin | owner |
| --- | --- | --- | --- |
| `orgs.view_organization` | yes | yes | yes |
| `orgs.view_member` | yes | yes | yes |
| `orgs.change_organization` (rename) | | yes | yes |
| `orgs.invite_member` | | yes | yes |
| `orgs.remove_member` | | yes | yes |
| `orgs.change_member_role` | | | yes |
| `orgs.delete_organization` | | | yes |

A project adds its own permissions per role in `settings.go`:

```go
func OrganizationRoles() orgs.RolePermissions {
	return orgs.RolePermissions{
		Member: []auth.Permission{"books.view_book"},
		Admin:  []auth.Permission{"books.change_book"},
		Owner:  []auth.Permission{"books.delete_book"},
	}
}
```

Sets are cumulative: an admin has every member permission, an owner every admin
permission, so list a permission once, at the lowest role that should have it.
An entry that is not `app.codename`, or that uses the reserved `orgs.` label,
fails `godjango check` (it is reported as `orgs.roles`, naming the entry) and
keeps the server from starting.

How the check is wired: `orgs.App` implements
`project.SettingsCheckProvider`, the optional interface through which
`Project.Check` hands the project's settings to an app. The app asserts the
settings implement `orgs.RolesProvider` (`OrganizationRoles()`) and runs
`orgs.ValidateRoles`. Settings that do not provide the method fail the check
too. `orgs.NewHandlers` validates the same declaration, so a hand-built server
refuses a bad entry as well.

### Role rules

Enforced server-side, whatever the UI shows. All are pure functions with
table-driven tests:

- Only an owner may grant or remove the `owner` role (`CanInviteWithRole`,
  `CanChangeRole`, `CanRemove`).
- An admin may remove only members whose role is `member`. An owner may remove
  anyone, subject to the next rule.
- An organization always keeps at least one active owner. Demoting, removing or
  leaving as the last active owner is refused (`ErrLastOwner`), also when every
  other owner is deactivated. A deactivated owner can be demoted or removed
  while an active one remains. `ChangeMemberRole`, `RemoveMember` and
  `LeaveOrganization` of the store refuse this whatever their `decide`
  function says, and without one.
- Deactivating a user is never refused. When an organization has nobody left who
  can name an owner, `godjango setorgowner <organization-slug> <username>`
  makes an active user an owner, member before or not
  (`Store.SetOwner`).
- In a personal organization the personal user is permanently an owner: the
  role cannot change, the user cannot be removed or leave, and the organization
  cannot be deleted. Everything else applies unchanged.

The helpers return `ErrNotAllowed` (answer 403) or one of the rule errors
(answer 422, text shown verbatim). The first applicable check wins, in this
order: permission, actor against target, personal owner, last owner. Setting a
role a member already has is allowed and changes nothing.

| Error | Message |
| --- | --- |
| `ErrInvalidRole` | Select a valid role. |
| `ErrLastOwner` | An organization must keep at least one owner. |
| `ErrPersonalOwnerRole` | The personal owner's role cannot change. |
| `ErrPersonalOwnerRemoval` | The personal owner cannot be removed. |
| `ErrPersonalLeave` | You cannot leave your personal organization. |
| `ErrPersonalDelete` | A personal organization cannot be deleted. |

## Slugs

A slug matches `^[a-z0-9](?:[a-z0-9-]{0,48}[a-z0-9])?$`: 1 to 50 lowercase
ASCII letters, digits and inner hyphens (`orgs.ValidSlug`).

When no slug is given, `orgs.SlugFromName` derives one: NFKC-normalise,
lowercase, replace every run of characters outside `[a-z0-9]` with one `-`,
trim `-`, cut to 50 characters, trim again; an empty result becomes `org`.
If that slug is taken, `-2`, `-3`, ... is appended and the lowest free suffix is
used, cutting the base only when the whole would exceed 50 characters.
`"Acme Corp"` becomes `acme-corp`; a second `alice` becomes `alice-2`; `"山田"`
becomes `org`.

Allocation always finds a free slug and costs a constant number of queries, not
one per taken suffix. One query reads every slug that can be a candidate of the
base (the base itself and everything that starts with `base-`, whatever number
of suffixes are taken), and the lowest free suffix is found in memory. The
insert then runs in a savepoint. An insert that loses a race for that slug (a
unique violation on `orgs_organizations.slug`) rules that candidate out for
good, reads the candidates again, and tries the lowest one not ruled out: every
retry moves to a candidate not tried before, whether or not the new read shows
the winner, so it holds under any isolation level, including the
personal-organization hook's, which runs in the auth store's transaction. There
is no attempt cap, so any number of concurrent creators of one base, such as a
burst of signups with non-Latin usernames (all base `org`), all succeed and take
the lowest free suffixes between them. An explicit slug is never retried: losing
the race for it is the 422 below. (The same username fails on the user row, as
before.) `orgs.UniqueSlug` remains as the one-candidate-at-a-time helper for a
caller whose own `taken` check is cheap; the store does not use it.

A personal organization is named after the username (cut to 100 characters, the
name limit) and its slug is derived from the username.

An explicit slug on the create form that is invalid answers 422 with
`Use 1-50 lowercase letters, digits or hyphens.`; one already taken answers 422
with `That slug is already taken.`

## Request resolution

Every organization route lives under `/o/{slug}/`. The organization middleware,
in order:

1. no signed-in user: `401 authentication_required`;
2. no organization with that slug: `404 not_found`;
3. the user is not a member: `404 not_found`, with a body identical to step 2,
   so a non-member cannot tell whether a slug exists;
4. otherwise it stores the organization and membership on the request, records
   the organization in the session as the last-used one (written only when the
   value changes) and calls the next handler.

Membership is read from the database on every request. A removed member's next
request is a 404; a demoted member's next request has the new role.

Recording another last-used organization changes the session, so two requests of
one session (two tabs, an htmx request the page fires) can write its row at the
same time. `web.SessionStore` writes through the
`web.PersistentSessionStore` it was given, always, so a type that wraps
`*auth.BunStore` to seal or audit the session data has its own `CreateSession`,
`UpdateSession`, `ExtendSession` and `DeleteSession` called. `auth.BunStore`
itself runs those four and `DeleteExpiredSessions` in a transaction opened `READ COMMITTED` on PostgreSQL,
whatever the database's `default_transaction_isolation` is: the later write waits
for the earlier one and applies, where `REPEATABLE READ` or `SERIALIZABLE` would
fail it with `40001` and answer 500 for a page that rendered. (Inside a
transaction the store is already bound to, by `RunInTx`, the write is a savepoint
and takes that transaction's isolation. SQLite runs the single statement as it is.)

### Public API

| Name | Purpose |
| --- | --- |
| `orgs.App` | the app value. List it after `auth.App`. Its migration creates the three tables. |
| `orgs.Current(request) (orgs.Context, bool)` | `Context{Organization, Membership}`. Reports false outside `/o/{slug}/`. |
| `orgs.HasPermission(request, perm) bool` | true exactly when the request has a membership whose role's cumulative set holds `perm`. False for everything without a membership, superusers included. |
| `orgs.RequirePermission(perm)` | middleware: no membership answers `404 not_found`, a membership without `perm` answers `403 permission_denied`. |
| `orgs.RouteProvider` | `OrgRoutes(chi.Router, web.RuntimeServices)`. An app implementing it has its routes mounted inside `/o/{slug}`, after the middleware: `/books/` answers at `/o/{slug}/books/` and never at `/books/`. |
| `orgs.Where(organization)` | `func(bun.QueryBuilder) bun.QueryBuilder` scoping a query, for `ApplyQueryBuilder` on select, update and delete. See [scoping queries](#scoping-queries). |
| `orgs.WhereGroup(organization, conditions)` | the same, with the conditions of the function kept together as one group. |
| `orgs.Commands(services)` | the `setorgowner` management command. |
| `orgs.IsLastOwner(err)` | whether an error says an organization would be left without an active owner. |
| `orgs.PersonalOrganizationHook()` | the `auth.UserCreatedHook` that creates the personal organization and owner membership inside the user-creation transaction. |
| `orgs.NewStore(db)` | queries and writes: `OrganizationBySlug`, `OrganizationByID`, `PersonalOrganization`, `Membership`, `UserMemberships`, `Members`, `CountOwners`, `SlugTaken`, `AddMembership`, `SetOwner`, `CreateOrganization`, `RunInTx` (`READ COMMITTED` on PostgreSQL, see Transactions and locks). |
| `orgs.NewHandlers(orgs.Config{...})` | the built-in pages. `Config`: `Store`, `Roles`, `SendInvitation`, optional `Home`, optional `Now`. |
| `orgs.LastOrganizationID`, `RememberOrganization`, `ForgetOrganization` | the session's last-used organization. |
| `orgs.Allowed`, `orgs.Permissions`, `orgs.ValidateRoles` | the permission decision and the declaration check. |

An application route reads the organization like this:

```go
func (App) OrgRoutes(router chi.Router, services web.RuntimeServices) {
	router.With(orgs.RequirePermission("books.view_book")).Get("/books/", func(w http.ResponseWriter, r *http.Request) {
		current, _ := orgs.Current(r)
		var books []Book
		err := services.Database.Bun().NewSelect().Model(&books).
			ApplyQueryBuilder(orgs.Where(current.Organization)).
			Scan(r.Context())
		if err != nil {
			web.WriteError(w, r, http.StatusInternalServerError, "books_unavailable")
			return
		}
		for _, book := range books {
			_, _ = w.Write([]byte(book.ID + "\n"))
		}
	})
}
```

A UUID is written as 8-4-4-4-12, that in `{}` or behind `urn:uuid:`, or as 32
hex digits. A `Store` method treats an id that is not a UUID like an id that
does not exist, on both databases: `ErrNotFound`, or an empty list or 0. `AddMembership`,
`CreateOrganization`, `CreateInvitation` and `AcceptInvitation` answer
`ErrNotFound` for a user or organization that does not exist, too.

### Scoping queries

`orgs.Where` adds `<alias>.organization_id = ?` to a query. On a select it also
replaces the table source of the model with the rows of the organization,
`(SELECT * FROM <source> WHERE organization_id = ?) AS <alias>`, so no `Where`,
`WhereOr` or `WhereGroup`, added before or after, reaches a row of another
organization. The source being a subquery:

- a select that already has a `ModelTableExpr` fails, and a `ModelTableExpr`
  set after `Where` removes the scope of the source;
- `GROUP BY` has to name every selected column;
- a column that `SELECT *` leaves out, such as `rowid` on SQLite or `ctid` on
  PostgreSQL, is not available.

An update or a delete gets the condition only. It fails when a condition it
already has is joined with `OR` outside a group. Put such conditions in
`orgs.WhereGroup`, which gives `(conditions) AND organization_id = ?`:

```go
_, err := db.NewDelete().Model((*Book)(nil)).
	ApplyQueryBuilder(orgs.WhereGroup(current.Organization, func(books bun.QueryBuilder) bun.QueryBuilder {
		return books.Where("title = ?", title).WhereOr("author = ?", author)
	})).
	Exec(ctx)
```

An `OR` added to an update or a delete after `Where` or `WhereGroup` is not seen,
and with it the query reaches rows of every organization.

### User-creation seam in `auth`

`auth.NewBunStore(db, auth.WithUserCreatedHook(hook))` registers hooks of type
`func(ctx context.Context, tx bun.IDB, user *auth.User) error`. `InsertUser`
inserts the user and runs every hook, in registration order, in one database
transaction. A hook error rolls the whole thing back, including the hook's own
writes, and `Manager.CreateUser` returns it. A store obtained from `RunInTx`
keeps the hooks. A hook must use only the `tx` it is given: SQLite allows one
connection, so a query on the pool from inside the transaction would deadlock.
A project that registers no hook inserts users exactly as before.

On PostgreSQL that transaction is opened `READ COMMITTED` whatever the
database's `default_transaction_isolation` is (S3f). A hook reads before the user
row is committed (the personal-organization hook reads the taken slugs); under a
`SERIALIZABLE` default two concurrent creations then fail with `40001`, which
nothing inside the transaction can retry. SQLite takes no options. This holds
when `InsertUser` opens the transaction, which is every creation the framework
makes (signup, `createsuperuser`, `Manager.CreateUser`). It holds as well for a
user created through the store `auth.BunStore.RunInTx` hands to its function, when
the store has a user-created hook registered: `RunInTx` opens that transaction
`READ COMMITTED` on PostgreSQL by the same rule, and the creation inside it is a
savepoint that inherits the isolation, so the hook runs at `READ COMMITTED` there
too. A store with no user-created hook registered passes no options, as it always
did: its `RunInTx` transaction runs at the database's
`default_transaction_isolation`, so an application that sets that default to
`SERIALIZABLE` for its own multi-statement logic keeps it. `RunInTx` takes no
options.

## Pages

Every built-in page is a full HTML page rendered through `view.Render` with
`view.NoStore`, built from `web/view` components. Every form carries the CSRF
token. A validation failure re-renders with 422; a successful POST answers 303
(HTMX requests get `HX-Redirect` and 204). A refused form that HTMX swaps in
place gets the posted form alone; a page that is asked for, over HTMX too, is
sent whole. `HEAD` answers like `GET`. Each page has an `<h1>` equal to its
title. Anonymous requests to organization routes get
`401 authentication_required`.

### Root and list

| Route | Behaviour |
| --- | --- |
| `GET /` | anonymous: 303 to `/accounts/login/`. Signed in: 303 to `/o/{slug}/` of the last-used organization if the user is still a member, otherwise of their personal organization. A user with no personal organization (created before organizations were enabled) is sent to `/orgs/`. |
| `GET /orgs/` | title `Organizations`. One link per membership, ordered by organization name then slug, text the name, href `/o/{slug}/`, followed by the role; a link `New organization` to `/orgs/new/`; and a `Sign out` button (see Organization home). |

### Create

`GET /orgs/new/` shows title `New organization` with fields `name` and `slug`
(optional; derived from the name when empty). `POST /orgs/new/`: the name is
required, trimmed, 1..100 characters (`Ensure this value has at most 100
characters.`), without null characters (`Null characters are not allowed.`); the
slug follows the rules above. Success creates the
organization (no `personal_user_id`) and the creator's `owner` membership in one
transaction and redirects to `/o/{slug}/`.

### Organization home

`GET /o/{slug}/`: title and heading are the organization name. It shows the
caller's role (`Your role: admin`) and links `Members`, `Settings` (only for
callers holding `orgs.change_organization` or `orgs.delete_organization`) and
`All organizations`, and a `Sign out` button: a form posting to
`/accounts/logout/` with the CSRF token (`view.ActionForm`), so a signed-in user
always has a way out. The default home and `/orgs/` carry it. A project may
replace the home page with `Config.Home`; the replacement still runs behind the
organization middleware and is the project's to complete, so it carries no
`Sign out` unless it adds one.

### Settings

- `GET /o/{slug}/settings/` needs `orgs.change_organization` (else 403). Title
  `Settings`, a `name` form, the slug shown read-only. `POST` validates the name
  as above and redirects back to the page.
- `POST /o/{slug}/delete/` needs `orgs.delete_organization` (else 403). Field
  `confirm` must equal the slug, else 422 `Type the organization's slug to
  confirm.`. A personal organization answers 422 `A personal organization
  cannot be deleted.`. Success deletes the organization (memberships and
  invitations cascade) and redirects to `/orgs/`. The delete form appears only
  for callers with the permission, on non-personal organizations.

### Members

- `GET /o/{slug}/members/` (any member), title `Members`. One row per member
  ordered by role (owner, admin, member) then username: username, email, role,
  joined date (`YYYY-MM-DD`), each row marked `data-testid="member-<username>"`.
- `POST /o/{slug}/members/{user_id}/role/` with `role` in `owner|admin|member`
  (anything else 422 `Select a valid role.`). Needs `orgs.change_member_role`.
  An unknown or non-member `user_id` is a 404. Rule violations are 422.
- `POST /o/{slug}/members/{user_id}/remove/` needs `orgs.remove_member`; an
  admin removing a non-`member` is 403. Removing oneself here is 403; leaving
  uses the next route.
- `POST /o/{slug}/leave/` (any member). The last active owner and a
  personal owner get 422. Success clears the last-used organization if it was this one and
  redirects to `/orgs/`.

Controls (role select, Remove, Leave) are rendered only where the caller may use
them; the server rules hold regardless.

### Invitations

An invitation is a bearer token bound to one organization and one role. The email
it names is where it is delivered, not an identity check: any signed-in user
holding a valid token may accept it. Tokens are single-use, expire after 7 days,
and only their SHA-256 hash is stored.

- `GET /o/{slug}/invitations/` needs `orgs.invite_member`. Title
  `Invitations`. Lists pending invitations (not accepted, not revoked, not
  expired, and whose inviter could still issue them, see below), newest first,
  each with a `Revoke` button, and a form with `email` and `role` (`member` by
  default, `admin`, and `owner` only for owners). An invitation is expired from
  the moment of its `expires_at`, not after it.
- `POST /o/{slug}/invitations/` validates the form (422), refuses `owner` from a
  non-owner (403), revokes any pending invitation for the same organization and
  email (compared case-insensitively), creates a 32-byte random token
  (base64url, no padding), calls `SendInvitation`, and answers 201 with the
  accept link shown once, in an element marked `data-testid="invitation-link"`.
  The email is trimmed, at most 254 characters; an omitted `role` means
  `member`. A non-owner asking for `owner` is refused with 403 before the rest of
  the form is judged. A `SendInvitation` error is logged (with the token redacted
  from it) and does not fail the request. The raw token is never in the database
  or on a later page view, and no log line written by the handlers holds it; the
  only log line that does is the generated default sender's `invitation created`
  (see Invitation delivery above).
- `POST /o/{slug}/invitations/{id}/revoke/` needs `orgs.invite_member`; an id
  from another organization is a 404, and so is one that is not pending (already
  accepted, revoked or expired) or that is not a UUID. Success sets `revoked_at`
  and redirects to the invitations page.
- `GET /invitations/{token}/` (outside `/o/`): an unknown, revoked, accepted or
  expired token, or one whose inviter could no longer issue it, is a 404 page,
  `This invitation is no longer valid.`. A valid
  token for an anonymous visitor shows `Join {organization}` with login and
  signup links that carry `next=/invitations/{token}/`; for a signed-in user it
  shows the organization, the role and an `Accept invitation` form.
- `POST /invitations/{token}/` (signed in): an invalid token is a 404; a user who
  is already a member keeps their membership and the invitation is marked
  accepted; otherwise the membership and the acceptance are written in one
  transaction. Two concurrent accepts create one membership and the second gets
  404. Success redirects to `/o/{slug}/`. An accept racing the deletion of its
  organization never answers 5xx: it gets the 404, or succeeds before the delete
  and the delete succeeds (see Transactions and locks).

**An invitation is usable only while its inviter could still issue it** (S26a).
The check is made when the invitation is read, not when it is created: the
pending list, the accept page and the accept POST all apply it, so they always
agree. An invitation is treated as invalid (404 `This invitation is no longer
valid.`, and absent from the pending list) when

- its inviter's account is deactivated (it works again when the account is active
  again within the seven days),
- its inviter is no longer a member of the organization (removed, or left),
- its inviter no longer holds `orgs.invite_member` (demoted to `member`),
- it is an `owner` invitation and its inviter is no longer an owner (an owner
  demoted to `admin` can no longer vouch for an owner link, but an `admin` or
  `member` link of theirs stays valid while they remain an admin), or
- its `invited_by_id` is NULL, which is what deleting the inviter's user at the
  database level leaves.

The rule is `CanInviteWithRole(inviter's current role, invitation role)`, the
rule that applied when the invitation was made. Nothing is written when an
invitation becomes invalid, so it follows the inviter both ways: an inviter
added back as an admin makes their still-pending links usable again. (A link
that was revoked, or replaced by a newer invitation for the same email, stays
revoked.) Creating an invitation still revokes every pending invitation for
that email, whether or not its inviter is still valid.

### Transactions and locks

Every write `orgs.Store` makes goes through `RunInTx`, so there is no statement at the
pool's default isolation: creating an organization, the members writes, creating,
accepting and revoking an invitation, renaming and deleting an organization, and
`AddMembership`. Every such transaction runs `READ COMMITTED` on PostgreSQL whatever the
database's `default_transaction_isolation` is (S3f). The locked read-then-write
paths take the organization row's lock in one statement and read afterwards;
each later statement then sees what the previous lock holder committed, which is
what keeps an organization's last owner and an email's single pending invitation
true. Under `REPEATABLE READ` the snapshot would predate the lock and under
`SERIALIZABLE` the second writer would fail with `40001`. SQLite has one
writer at a time and takes no options.

The writes of the store take their locks in one order (S26b): **user rows first,
then the organization row, then the rows that hang off it** (memberships,
invitations).
Deleting a user locks the user's row before the database trigger locks the
organizations they own, so every write of the store that refers to existing
users locks those rows first: `SELECT ... FOR KEY SHARE` on `auth_users`, ordered
by id, in a statement of its own. A write and a delete of its user therefore
take turns. The one that comes second sees what the first did: a write finds the
user gone (`ErrNotFound`), a delete counts the owners the write left.
`DeleteOrganization`'s `DELETE` locks the organization and then cascades to its
children, so every write that touches a child takes the organization lock before
its first child row:

| Write | User rows | Organization lock | Then |
| --- | --- | --- | --- |
| change role, remove, leave | the actor and the target | `FOR UPDATE` | membership rows |
| create invitation | the inviter | `FOR NO KEY UPDATE` | invitation rows |
| accept invitation | the accepting user | `FOR SHARE` | invitation row, then the membership insert |
| set an owner | the new owner | `FOR UPDATE` | membership row |
| add a membership | the new member | the key share of the insert's foreign key | membership row |
| create an organization | the owner | none: the row is new | membership row |
| delete organization | none | the `DELETE` itself | cascade to memberships and invitations |
| delete a user (database trigger) | the `DELETE` itself | `FOR UPDATE` on the organizations the user owns, ordered by id | the count of the other active owners |
| revoke invitation | none | none: one `UPDATE` of one invitation row, which holds nothing else while it waits | |
| rename organization | none | the `UPDATE` itself, on the organization row; it touches no child row | |

One `DELETE` of several users locks them one after another, with the
organizations of each in between, so no order in the store can fit it. A write
that refers to one of the later users at that moment can end in a deadlock:
PostgreSQL ends the write or the `DELETE` with `40P01`, and nothing of that side
is done. Delete users one per transaction, or retry on `40P01`; a write that is
run again answers `ErrNotFound` for a user who is gone.

Deleting an organization and deleting a user at the same moment can also end in
`40P01`, when an invitation of that organization names the user twice, as inviter
and as the one who accepted: the delete of the user changes that invitation a
second time and asks for the organization, which `DeleteOrganization` holds.
PostgreSQL ends one of the two, and nothing is half done: retry it.

An accept racing a delete therefore waits for it and finds the organization
gone (404), or finishes first and the delete waits for it; a revoke, a member
removal, a leave, a role change or an invitation racing a delete likewise end in
success or 404. The share lock an accept takes conflicts with the `FOR UPDATE`
of the members writes, so the check that the inviter could still issue the
invitation cannot race the inviter's removal.

The pages sit on these `orgs.Store` methods, which an application can call too:
`CreateInvitation` (returns the invitation and its raw token, once),
`PendingInvitations`, `RevokeInvitation`, `InvitationByToken` and
`AcceptInvitation` (one transaction; `ErrNotFound` for every unusable token,
including one whose inviter could no longer issue it).
`orgs.InvitationLifetime` is the 7 days. The token is hashed as the text that
appears in the link, so a row is found by `SHA-256(token)` and the raw value is
never compared.

## Testing with `orgstest`

`orgs/orgstest` is the kit for testing organization behaviour, for the framework
and for projects. It builds a real server (request id, recovery, security
headers, database-backed sessions, CSRF, authentication, the auth pages and the
organization handlers) on a throwaway SQLite database, or PostgreSQL with
`orgstest.Postgres()`:

```go
env := orgstest.New(t, orgstest.WithApps(booksApp{}), orgstest.WithRoles(roles))
alice := env.NewUser("alice")          // gets a personal organization, as in production
acme := env.CreateOrganization(alice, "Acme", "acme")
bob := env.NewUser("bob")
env.AddMember(acme, bob, orgs.RoleMember)

page := env.LoginAs(bob).Get("/o/acme/invitations/")
if page.Status != 403 {
	t.Fatal(page.Status, page.ErrorCode()) // 403, "permission_denied"
}
```

Options: `Postgres`, `WithRoles`, `WithApps`, `WithHome`, `WithClock`,
`WithInvitationError`. The migrations of the apps passed with `WithApps` are
applied with those of `auth` and `orgs`. `Page.Forms` and `Client.Submit` send
what a browser sends: the selected option of a select (else the first one that
is not disabled, all selected ones with `multiple`), the text of a textarea, a
checkbox or radio button only when it is checked (`on` when it has no value),
the name and value of the first submit button, and no disabled control.
`Form.Fields` lists the names of the visible inputs. `Env` creates users without passwords, because password
hashing is deliberately slow, and logs in through a test-only route; use
`NewUserWithPassword` and the real login form when a test is about login itself.
`Client` sends GET and form POSTs with or without the CSRF token and as HTMX;
`Page` reads the status, location, title, heading, text, links, forms, field
errors and `data-testid` elements of a response without any HTML dependency.
`env.Invitations()` returns what the configured sender received.
