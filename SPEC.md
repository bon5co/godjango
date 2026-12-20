# SPEC: Organizations (`orgs`) and signup

Status: authoritative for the `orgs` build. Every story (S1, S2, ...) is a
rule a test can check. Where this file and existing code disagree, this file
wins; no backwards compatibility with the current framework API is required.

## 0. Rulings this spec carries (Handler, 2026-12-20)

1. The current organization is resolved from the URL: `/o/{slug}/...`.
2. Roles are fixed: `owner`, `admin`, `member`, each with a permission set.
3. Every user always has a personal organization. No setting turns this off.
4. `godjango startproject` chooses whether a project has organizations.
5. GoDjangGo ships `/accounts/signup/`.

Orchestrator decisions inside those rulings (recorded so nobody re-decides):

- Signup ships in **every** generated project. When the project has
  organizations, creating any user also creates that user's personal
  organization (S10).
- Membership is the only way into an organization. `is_superuser`, `is_staff`
  and global (`auth`) permissions grant nothing inside `/o/{slug}/`.
- Org slugs are immutable after creation. There is no rename-slug flow, so no
  old-URL redirects exist.
- An invitation is a bearer token bound to one organization and one role. The
  email it names is where it is delivered, not an identity check: any signed-in
  user holding a valid token may accept it. Tokens are single-use, expire after
  7 days, and only their SHA-256 hash is stored.
- Anonymous requests to org routes get the framework's existing refusal:
  `401 authentication_required` (same as `web.RequireAuthentication`).
- The framework's built-in pages render with the existing `web/view`
  components (`Page`, `Form`, `Paragraph`, `Link`, plus any new component
  added to `web/view` itself). No new CSS framework.

## 1. Package layout

| Path | Owns |
| --- | --- |
| `orgs/` (new package `github.com/bon5co/godjango/orgs`) | models, store, roles and permissions, middleware, request accessors, query scoping, personal-org hook, HTTP handlers for every org page |
| `orgs/migrations/` | one migration pair per dialect, see section 2 |
| `auth/` | the user-creation seam (S9) |
| `web/auth_http.go` (or a new `web/signup.go`) | `/accounts/signup/` |
| `management/scaffold.go`, `management/global_cli.go` | `--orgs` flag, marker, generated wiring |
| `docs/organizations.md` (new) | user-facing documentation of everything below |

`orgs.App` is the project app value, name `"orgs"`, implementing
`migrations.Provider`.

## 2. Data model

One migration, identity `20261220120000_orgs`, with files
`20261220120000_orgs.tx.up.sql`, `.tx.down.sql` (PostgreSQL) and
`20261220120000_orgs.sqlite.up.sql`, `.sqlite.down.sql` (SQLite), following
the auth app's pattern.

```
orgs_organizations
  id               uuid PK
  name             text NOT NULL                      -- 1..100 chars after trim
  slug             text NOT NULL UNIQUE               -- see S4
  personal_user_id uuid NULL UNIQUE REFERENCES auth_users(id) ON DELETE CASCADE
  created_at       timestamptz NOT NULL

orgs_memberships
  organization_id  uuid NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE
  user_id          uuid NOT NULL REFERENCES auth_users(id) ON DELETE CASCADE
  role             text NOT NULL CHECK (role IN ('owner','admin','member'))
  created_at       timestamptz NOT NULL
  PRIMARY KEY (organization_id, user_id)
  INDEX (user_id)

orgs_invitations
  id               uuid PK
  organization_id  uuid NOT NULL REFERENCES orgs_organizations(id) ON DELETE CASCADE
  email            text NOT NULL
  role             text NOT NULL CHECK (role IN ('owner','admin','member'))
  token_hash       text NOT NULL UNIQUE               -- hex SHA-256 of the raw token
  invited_by_id    uuid NULL REFERENCES auth_users(id) ON DELETE SET NULL
  created_at       timestamptz NOT NULL
  expires_at       timestamptz NOT NULL               -- created_at + 7 days
  accepted_at      timestamptz NULL
  accepted_by_id   uuid NULL REFERENCES auth_users(id) ON DELETE SET NULL
  revoked_at       timestamptz NULL
```

Data is typed columns only; no JSON or blob columns.

- **S1** `godjango migrate` on a fresh PostgreSQL and a fresh SQLite database of an
  `--orgs` project creates all three tables; `migrationstatus` lists
  `20261220120000_orgs` as applied (existing `[X] <name>` format); rolling it back drops the three tables
  and leaves `auth_*` tables intact.
- **S2** A project without orgs has none of the three tables after `migrate`.

## 3. Roles and permissions

Permissions use the existing `auth.Permission` `"app.codename"` form.

Built-in org permissions (fixed, not configurable):

| Permission | member | admin | owner |
| --- | --- | --- | --- |
| `orgs.view_organization` | yes | yes | yes |
| `orgs.view_member` | yes | yes | yes |
| `orgs.change_organization` (rename) | | yes | yes |
| `orgs.invite_member` | | yes | yes |
| `orgs.remove_member` | | yes | yes |
| `orgs.change_member_role` | | | yes |
| `orgs.delete_organization` | | | yes |

Application permissions: the project declares them per role in its settings
(section 7) as `orgs.RolePermissions{Member, Admin, Owner []auth.Permission}`.
Sets are cumulative: an admin has every member permission, an owner has every
admin permission. An entry not in `app.codename` form, or using the reserved
`orgs.` app label, makes `project.Check` fail (and the server refuse to start)
with a message naming the bad entry.

- **S3** `orgs.HasPermission(request, perm)` returns true exactly when the request
  carries an org membership (section 5) and `perm` is in that membership role's
  cumulative set (built-in table plus project-declared). It returns false for any
  permission when there is no membership, including for superusers.
- **S3a** `orgs.RequirePermission(perm)` middleware: no membership on the request
  answers `404 not_found`; a membership without `perm` answers
  `403 permission_denied`; otherwise calls the next handler.

Role rules (all enforced server-side, independent of what the UI shows):

- **S3b** Only an owner may grant or remove the `owner` role, by invitation or role
  change.
- **S3c** An admin may remove only members whose role is `member`. An owner may
  remove anyone, subject to S3d.
- **S3d** An organization always keeps at least one owner. Demoting, removing, or
  the leaving of its last owner is refused.
- **S3e** In a personal organization, the personal user is permanently an owner:
  their role cannot be changed, they cannot be removed, they cannot leave, and the
  organization cannot be deleted. Every other rule (inviting, other members,
  rename) applies to personal organizations unchanged.

- **S3f** S3d and every other locked read-then-write in `orgs` hold whatever the database's default transaction isolation is (the store sets the isolation it relies on explicitly).

## 4. Slugs

- **S4** A slug matches `^[a-z0-9](?:[a-z0-9-]{0,48}[a-z0-9])?$` (1 to 50
  characters, lowercase ASCII letters, digits and inner hyphens).
- **S4a** Slug derivation from a name or username, used whenever no slug is given:
  NFKC-normalise, lowercase, replace every run of characters outside `[a-z0-9]`
  with one `-`, trim leading and trailing `-`, cut to 50 characters and trim
  `-` again; an empty result becomes `org`. If that slug is taken, append
  `-2`, `-3`, ... (cutting the base so the whole stays within 50 characters),
  choosing the lowest free suffix. Allocation always finds a free slug: any number of concurrent creators of the same base all succeed (no 5xx), and allocating costs a constant number of queries, not one per taken suffix. Examples: `"Acme Corp"` -> `acme-corp`;
  `"alice"` taken -> `alice-2`; `"山田"` -> `org`.
- **S4b** A slug given explicitly on the create form that is invalid re-renders
  the form with 422 and the field error
  `Use 1-50 lowercase letters, digits or hyphens.`; one already taken re-renders
  with 422 and `That slug is already taken.`

## 5. Request resolution

- **S5** Every org route lives under `/o/{slug}/`. The org middleware, in order:
  1. no authenticated user -> `401 authentication_required`;
  2. no organization with that slug -> `404 not_found`;
  3. the user has no membership in it -> `404 not_found` (identical body to 2,
     so a non-member cannot tell whether the slug exists);
  4. otherwise stores the organization and membership on the request context,
     records the organization id in the session as the last-used organization,
     and calls the next handler.
- **S5a** `orgs.Current(request) (orgs.Context, bool)` returns the organization
  (`ID, Name, Slug, PersonalUserID, CreatedAt`) and the membership
  (`UserID, Role, CreatedAt`). Outside `/o/{slug}/` it reports false.
- **S5b** Membership is read from the database on every request, so a removed
  member's very next request gets 404 and a demoted member's next request has the
  new role.
- **S5c** Applications add org routes by implementing
  `orgs.RouteProvider { OrgRoutes(chi.Router, web.RuntimeServices) }`. Those
  routes are mounted inside the `/o/{slug}` sub-router, after the org
  middleware. An app route registered as `/books/` answers at
  `/o/{slug}/books/` and never at `/books/`.
- **S5d** `orgs.Where(org) func(bun.QueryBuilder) bun.QueryBuilder` adds
  `<table alias>.organization_id = ?` for use with `ApplyQueryBuilder` on select,
  update and delete queries. A test with two organizations proves a scoped select
  returns only the first organization's rows and a scoped update/delete touches
  only them.

## 6. Users and personal organizations

- **S9 User-creation seam.** `auth.BunStore` creates a user inside one database
  transaction and runs every registered user-created hook
  (`func(ctx context.Context, tx bun.IDB, user *auth.User) error`) inside that
  same transaction, after the user row is inserted. A hook error rolls back the
  user row and is returned by `Manager.CreateUser`. Hooks are registered when
  the store is built (`auth.NewBunStore(db, auth.WithUserCreatedHook(h))` or an
  equivalent option form).
- **S10** `orgs.PersonalOrganizationHook()` creates, in the hook transaction, an
  organization named after the username, slug derived per S4a from the username,
  `personal_user_id` = the user, and an `owner` membership for the user.
  In an `--orgs` project this hook is wired into every place the generated
  project builds an auth store (server, `createsuperuser`, `changepassword`,
  app commands through `ProjectServices`), so each of these creates exactly one
  personal organization per new user:
  - `/accounts/signup/` (S11),
  - `godjango createsuperuser`,
  - any app calling `RuntimeServices.Users.CreateUser`.
- **S10a** If the personal organization cannot be created, no user row exists
  afterwards (proved by a test with a failing hook and by a test where the
  database rejects the org insert).
- **S10b** A user deleted at the database level takes their personal organization
  (cascade) and their memberships with them. The framework ships no user-deletion
  feature; that is out of scope.

## 7. Signup (every project)

`GET /accounts/signup/` renders a form; `POST` processes it. Fields, in order:
`username` (Username), `email` (Email address), `password1` (Password),
`password2` (Confirm password), hidden `next`. Submit label `Sign up`, page
title `Sign up`.

- **S11** Valid POST creates an active, non-staff, non-superuser user through
  `Manager.CreateUser`, logs the user in (session cycled, same as login), and
  redirects 303 to `next` when it is a safe redirect (same rule as login),
  otherwise to `/`. HTMX requests get `HX-Redirect` + 204, as login does.
- **S11a** Validation, each re-rendering the form with status 422, keeping the
  entered username and email but never a password:
  - any field empty -> `This field is required.` on that field (the existing form
    message);
  - username longer than 150 characters or containing anything outside
    letters, digits and `@ . + - _` ->
    `Enter a valid username: letters, digits and @/./+/-/_ only.`;
  - username already taken (after NFKC normalisation) ->
    `A user with that username already exists.`;
  - invalid email -> the existing `Form.Email` message;
  - `password1` shorter than 8 characters -> the existing `MinLength` message;
  - `password1` != `password2` -> `The two password fields did not match.` on
    `password2`.
- **S11b** An already signed-in user who GETs `/accounts/signup/` is redirected 303
  to `/`.
- **S11c** The login page shows a link to `/accounts/signup/` (preserving `next`),
  and the signup page shows a link to `/accounts/login/` (preserving `next`).
- **S11d** CSRF applies to the POST like every other form.

## 8. Organization pages (`--orgs` projects)

Every page is a full HTML page rendered through `view.Render` with `view.NoStore`;
every form carries the CSRF token. Validation failures re-render with 422.
Successful POSTs redirect 303 (HTMX: `HX-Redirect` + 204). Each page has an
`<h1>` equal to its title.

### 8.1 Root and list

- **S12** `GET /` in an `--orgs` project: anonymous -> 303 to `/accounts/login/`;
  signed in -> 303 to `/o/{slug}/` of the last-used organization if the user is
  still a member of it, otherwise of their personal organization.
- **S13** `GET /orgs/` (signed in; anonymous 401): title `Organizations`; one
  link per membership, ordered by organization name then slug, text = organization
  name, href `/o/{slug}/`, each followed by the role; and a link
  `New organization` to `/orgs/new/`.

### 8.2 Create

- **S14** `GET /orgs/new/` title `New organization`, fields `name` (Name) and
  `slug` (Slug, optional, hint: derived from the name when empty).
  `POST /orgs/new/`: name required, trimmed, 1..100 characters (longer ->
  `Ensure this value has at most 100 characters.`); slug optional (S4b). Success
  creates the organization (`personal_user_id` NULL) and an `owner` membership
  for the creator in one transaction, then 303 to `/o/{slug}/`.

### 8.3 Organization home and navigation

- **S15** `GET /o/{slug}/` title = organization name. Shows the caller's role and
  links `Members` (`/o/{slug}/members/`), `Settings` (`/o/{slug}/settings/`,
  only when the caller has `orgs.change_organization` or
  `orgs.delete_organization`), `All organizations` (`/orgs/`). A project may
  replace this page by passing its own handler in the orgs configuration; the
  replacement still runs behind the org middleware.

- **S15a** `GET /o/{slug}/` (the default home) and `GET /orgs/` show a `Sign out` button: a form posting to `/accounts/logout/` with the CSRF token.

### 8.4 Settings

- **S16** `GET /o/{slug}/settings/` needs `orgs.change_organization` (else 403).
  Title `Settings`. Form `name` -> `POST /o/{slug}/settings/` with the same name
  validation as S14; success 303 back to `/o/{slug}/settings/`. The slug is shown
  read-only.
- **S17** Delete: `POST /o/{slug}/delete/` needs `orgs.delete_organization` (else
  403). Field `confirm` must equal the slug, else 422 with
  `Type the organization's slug to confirm.`. A personal organization answers
  422 with `A personal organization cannot be deleted.` Success deletes the
  organization (memberships and invitations cascade) and 303 to `/orgs/`. The
  delete form appears on the settings page only for callers with the permission
  and only for non-personal organizations.

### 8.5 Members

- **S18** `GET /o/{slug}/members/` (any member). Title `Members`. One row per
  member ordered by role (owner, admin, member) then username: username, email,
  role, joined date (`YYYY-MM-DD`). Each row carries
  `data-testid="member-<username>"`.
- **S19** Change role: `POST /o/{slug}/members/{user_id}/role/`, field `role` in
  `owner|admin|member` (anything else 422 `Select a valid role.`). Needs
  `orgs.change_member_role` (else 403). Unknown user or non-member `user_id` ->
  404. S3d/S3e violations -> 422 with `An organization must keep at least one owner.`
  / `The personal owner's role cannot change.`. Success 303 to
  `/o/{slug}/members/`.
- **S20** Remove: `POST /o/{slug}/members/{user_id}/remove/`. Needs
  `orgs.remove_member` (else 403), plus S3c (admin removing a non-`member` -> 403
  `permission_denied`). S3d/S3e violations -> 422 with the messages in S19 (S3e:
  `The personal owner cannot be removed.`). Success deletes the membership and
  303 to `/o/{slug}/members/`. Removing oneself through this route is refused with
  403; leaving uses S21.
- **S21** Leave: `POST /o/{slug}/leave/` (any member). S3d -> 422
  `An organization must keep at least one owner.`; S3e -> 422
  `You cannot leave your personal organization.`. Success deletes the membership,
  and if the session's last-used organization was this one it is cleared; 303 to
  `/orgs/`.
- Controls on the members page (role select, Remove, Leave) are rendered only
  where the caller is allowed to use them; the server rules above hold regardless.

### 8.6 Invitations

- **S22** `GET /o/{slug}/invitations/` needs `orgs.invite_member` (else 403).
  Title `Invitations`. Lists pending invitations (not accepted, not revoked, not
  expired), newest first: email, role, invited by, expiry date, a `Revoke`
  button. Form: `email` (required, valid email), `role` (`member` default,
  `admin`, and `owner` only offered to owners).
- **S23** `POST /o/{slug}/invitations/`: validation 422 as for any form; role
  `owner` from a non-owner -> 403. Success: revokes any pending invitation for the
  same organization and same email (email compared case-insensitively), creates a
  new invitation with a 32-byte random token (base64url, no padding), stores only
  its SHA-256 hex hash, calls the configured
  `SendInvitation(ctx, orgs.InvitationMessage{Organization, Email, Role, InvitedBy, URL})`
  where `URL` is `/invitations/{token}/`, and re-renders the invitations page
  with status 201 showing the accept link once in an element with
  `data-testid="invitation-link"`. A `SendInvitation` error is logged and does
  not fail the request (the link is still shown).
- **S23a** The raw token never appears in the database, in any log line other than
  the single `invitation created` line written by the generated default sender
  (S27, which is the local delivery channel), or on any later page view.
- **S24** Revoke: `POST /o/{slug}/invitations/{id}/revoke/` needs
  `orgs.invite_member`; an id belonging to another organization -> 404. Sets
  `revoked_at`; 303 to `/o/{slug}/invitations/`.
- **S25** `GET /invitations/{token}/` (outside `/o/`). An unknown, revoked,
  accepted or expired token -> 404 page with text
  `This invitation is no longer valid.`. Valid token, anonymous visitor -> 200
  page titled `Join {organization name}` with links
  `/accounts/login/?next=/invitations/{token}/` and
  `/accounts/signup/?next=/invitations/{token}/`. Valid token, signed-in user ->
  200 page with the organization name, the role, and an `Accept invitation` form
  posting to the same URL.
- **S26** `POST /invitations/{token}/` (signed in; anonymous 401). Invalid token as
  S25 -> 404. Already a member -> invitation marked accepted, membership unchanged,
  303 to `/o/{slug}/`. Otherwise, in one transaction: create the membership with
  the invitation's role, set `accepted_at` and `accepted_by_id`; 303 to
  `/o/{slug}/`. Accepting twice concurrently creates one membership and the
  second POST gets 404.
- **S26a** An invitation is usable only while its inviter could still issue it. At accept time (S25 GET and S26 POST) an invitation whose inviter is no longer a member of the organization, no longer has `orgs.invite_member`, or (for an `owner` invitation) is no longer an owner, or whose `invited_by_id` is NULL, is treated as invalid: 404 with `This invitation is no longer valid.`. It is also left out of the S22 pending list.
- **S26b** An accept racing the deletion of its organization never answers 5xx: the accept gets 404 (S25 text) or succeeds before the delete, and the delete succeeds.
- **S27** The generated project's `SendInvitation` default writes the invitation
  URL to the server log at INFO (`invitation created`, with organization slug,
  email and URL) and returns nil, so invitations work locally without mail.
  It sits in the generated server main next to `SendReset`, with a comment
  saying where to plug real delivery.

### 8.7 Public configuration names (fixed by the foundation)

- `orgs.NewHandlers(orgs.Config) (*orgs.Handlers, error)`.
- `orgs.Config{Store *orgs.Store; Roles orgs.RolePermissions; SendInvitation func(context.Context, orgs.InvitationMessage) error; Home http.Handler; Now func() time.Time}`.
  `Home` replaces the S15 page; `SendInvitation` replaces delivery (S23, S27).
- `orgs.InvitationMessage{Organization orgs.Organization; Email string; Role orgs.Role; InvitedBy *auth.User; URL string}`.
- `auth.NewBunStore(db *database.DB, options ...auth.StoreOption)`, `auth.WithUserCreatedHook(auth.UserCreatedHook) auth.StoreOption` (options accumulate), `orgs.PersonalOrganizationHook() auth.UserCreatedHook`.

## 9. Project generation

- **S28** `godjango startproject [--db postgres|sqlite] [--orgs] <name>`. Usage
  text and `docs/management-cli.md` list `--orgs`.
- **S29** With `--orgs`: the `.godjango` marker gains the line `orgs=true`;
  `internal/project/apps.go` lists `auth.App`, then `orgs.App`, then the project
  apps; the generated server wires the personal-org hook (S10), the org routes
  (section 8), `SendInvitation` (S27) and the root redirect (S12);
  `internal/project/settings.go` gains
  `func OrganizationRoles() orgs.RolePermissions` returning empty sets with a
  comment explaining cumulative roles.
- **S29a** Without `--orgs`: none of the above appears, `apps.go` lists only
  `auth.App` and the project apps, signup still works, and `/` is not registered
  by the framework.
- **S30** `godjango startapp <name>` in an `--orgs` project keeps `orgs.App` in the
  regenerated `apps.go` (read from the marker); in a project without orgs it does
  not add it.
- **S31** Each of the four combinations (`--orgs` on/off x postgres/sqlite)
  generates a project for which `go build ./...`, `go vet ./...`,
  `go test ./...`, `godjango migrate` and `godjango check` succeed.

## 10. Not in scope

Billing, seats, email delivery, subdomain routing, custom roles, slug renames,
user deletion, per-object permissions, org-scoped API tokens, and changes to
otterkeeper.

## 11. Done means

- `go build ./... && go vet ./... && go test -count=1 ./...` green in the
  framework module, run on the Mac.
- PostgreSQL integration tests (`-tags=integration`, `GODJANGO_TEST_DATABASE_URL`)
  green, and the e2e module green, run on the Mac.
- The hidden acceptance suite green on both PostgreSQL and SQLite.
- An independent adversarial review with no unresolved confirmed finding.
- A headed browser walkthrough (sloth-browser, screenshots per step) of: signup ->
  lands on personal org -> create org -> invite -> second user signs up through the
  invite link -> accepts -> owner changes role -> admin removes member -> leave.
