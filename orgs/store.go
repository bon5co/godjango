package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/uuidspelling"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

var (
	// ErrNotFound means no row matched.
	ErrNotFound = errors.New("godjango orgs: not found")
	// ErrSlugTaken means another organization already uses the slug.
	ErrSlugTaken = errors.New("godjango orgs: slug is already taken")
	// ErrInvalidSlug means a given slug does not match S4.
	ErrInvalidSlug = errors.New("godjango orgs: invalid slug")
)

// Store is the Bun-backed persistence for organizations, memberships and
// invitations. It is safe for concurrent use. Later features add methods to it
// in their own files; they use the unexported db field or RunInTx.
type Store struct {
	db  *bun.DB
	now func() time.Time
}

// NewStore builds a store over the project's database.
func NewStore(db *database.DB) *Store {
	return &Store{db: db.Bun(), now: func() time.Time { return time.Now().UTC() }}
}

// DB returns the connection pool for queries the store has no method for.
func (store *Store) DB() bun.IDB { return store.db }

// RunInTx runs fn in one transaction. Inside it, use only tx: on SQLite the
// pool holds a single connection, which the transaction already owns.
//
// S3f: the isolation the store relies on is set explicitly. On PostgreSQL the
// transaction is READ COMMITTED whatever
// default_transaction_isolation says: every locked read-then-write in this
// package takes the row lock first and then reads, and relies on each
// statement after the lock seeing what the lock holder before it committed.
// SQLite has one writer at a time and takes no options.
func (store *Store) RunInTx(ctx context.Context, fn func(ctx context.Context, tx bun.IDB) error) error {
	return store.db.RunInTx(ctx, txOptions(store.db), func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

// txOptions are the options every transaction of this package begins with:
// READ COMMITTED on PostgreSQL (S3f), none on SQLite. A savepoint, which is
// what a transaction opened on an existing transaction is, takes no options
// and inherits its parent's isolation.
func txOptions(idb bun.IDB) *sql.TxOptions {
	if idb.Dialect().Name() == dialect.PG {
		return &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	return nil
}

// OrganizationBySlug returns the organization with this slug, or ErrNotFound.
func (store *Store) OrganizationBySlug(ctx context.Context, slug string) (*Organization, error) {
	return organizationWhere(ctx, store.db, "slug = ?", slug)
}

// OrganizationByID returns the organization with this id, or ErrNotFound.
func (store *Store) OrganizationByID(ctx context.Context, id string) (*Organization, error) {
	id, ok := canonicalID(id)
	if !ok {
		return nil, ErrNotFound
	}
	return organizationWhere(ctx, store.db, "id = ?", id)
}

// PersonalOrganization returns a user's personal organization, or ErrNotFound.
func (store *Store) PersonalOrganization(ctx context.Context, userID string) (*Organization, error) {
	userID, ok := canonicalID(userID)
	if !ok {
		return nil, ErrNotFound
	}
	return organizationWhere(ctx, store.db, "personal_user_id = ?", userID)
}

func organizationWhere(ctx context.Context, idb bun.IDB, condition string, value string) (*Organization, error) {
	organization := new(Organization)
	err := idb.NewSelect().Model(organization).Where(condition, value).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return organization, nil
}

// Membership returns the user's membership in the organization, or ErrNotFound.
func (store *Store) Membership(ctx context.Context, organizationID, userID string) (*Membership, error) {
	organizationID, organizationOK := canonicalID(organizationID)
	userID, userOK := canonicalID(userID)
	if !organizationOK || !userOK {
		return nil, ErrNotFound
	}
	membership := new(Membership)
	err := store.db.NewSelect().
		Model(membership).
		Where("organization_id = ?", organizationID).
		Where("user_id = ?", userID).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return membership, nil
}

// UserMemberships lists the organizations a user belongs to, ordered by
// organization name then slug.
func (store *Store) UserMemberships(ctx context.Context, userID string) ([]UserMembership, error) {
	userID, ok := canonicalID(userID)
	if !ok {
		return []UserMembership{}, nil
	}
	type row struct {
		ID             string    `bun:"id"`
		Name           string    `bun:"name"`
		Slug           string    `bun:"slug"`
		PersonalUserID *string   `bun:"personal_user_id"`
		CreatedAt      time.Time `bun:"created_at"`
		Role           Role      `bun:"role"`
		JoinedAt       time.Time `bun:"joined_at"`
	}
	var rows []row
	err := store.db.NewSelect().
		TableExpr("orgs_memberships AS m").
		Join("JOIN orgs_organizations AS o ON o.id = m.organization_id").
		ColumnExpr("o.id, o.name, o.slug, o.personal_user_id, o.created_at").
		ColumnExpr("m.role, m.created_at AS joined_at").
		Where("m.user_id = ?", userID).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	memberships := make([]UserMembership, 0, len(rows))
	for _, found := range rows {
		memberships = append(memberships, UserMembership{
			Organization: Organization{
				ID: found.ID, Name: found.Name, Slug: found.Slug,
				PersonalUserID: found.PersonalUserID, CreatedAt: found.CreatedAt,
			},
			Role:     found.Role,
			JoinedAt: found.JoinedAt,
		})
	}
	// Sorted here, byte-wise, so SQLite and PostgreSQL order identically
	// whatever collation the database was created with.
	sort.SliceStable(memberships, func(i, j int) bool {
		left, right := memberships[i].Organization, memberships[j].Organization
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		return left.Slug < right.Slug
	})
	return memberships, nil
}

// Members lists an organization's members with their usernames and emails,
// ordered by role (owner, admin, member) then username.
func (store *Store) Members(ctx context.Context, organizationID string) ([]Member, error) {
	organizationID, ok := canonicalID(organizationID)
	if !ok {
		return []Member{}, nil
	}
	type row struct {
		UserID   string    `bun:"user_id"`
		Username string    `bun:"username"`
		Email    string    `bun:"email"`
		Role     Role      `bun:"role"`
		JoinedAt time.Time `bun:"joined_at"`
	}
	var rows []row
	err := store.db.NewSelect().
		TableExpr("orgs_memberships AS m").
		Join("JOIN auth_users AS u ON u.id = m.user_id").
		ColumnExpr("m.user_id, u.username, u.email, m.role, m.created_at AS joined_at").
		Where("m.organization_id = ?", organizationID).
		Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	members := make([]Member, 0, len(rows))
	for _, found := range rows {
		members = append(members, Member(found))
	}
	sort.SliceStable(members, func(i, j int) bool {
		if members[i].Role.Rank() != members[j].Role.Rank() {
			return members[i].Role.Rank() < members[j].Role.Rank()
		}
		return members[i].Username < members[j].Username
	})
	return members, nil
}

// CountOwners returns how many owners the organization has, deactivated ones
// included. The last-owner rule counts active owners only (MemberFacts.Owners).
func (store *Store) CountOwners(ctx context.Context, organizationID string) (int, error) {
	organizationID, ok := canonicalID(organizationID)
	if !ok {
		return 0, nil
	}
	var owners int
	err := store.db.NewRaw(
		"SELECT count(*) FROM orgs_memberships WHERE organization_id = ? AND role = ?",
		organizationID, RoleOwner,
	).Scan(ctx, &owners)
	return owners, err
}

// activeOwners returns the ids of the owners of the organization whose account
// is active.
func activeOwners(ctx context.Context, idb bun.IDB, organizationID string) (map[string]bool, error) {
	var ids []string
	err := idb.NewSelect().
		TableExpr("orgs_memberships AS m").
		Join("JOIN auth_users AS u ON u.id = m.user_id").
		ColumnExpr("m.user_id").
		Where("m.organization_id = ?", organizationID).
		Where("m.role = ?", RoleOwner).
		Where("u.is_active = ?", true).
		Scan(ctx, &ids)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]bool, len(ids))
	for _, id := range ids {
		owners[id] = true
	}
	return owners, nil
}

// ownersFor is the number of owners the last-owner rule counts when it decides
// about target: the active owners, and the target itself when it is an owner,
// active or not. A target that is an owner is the last one when that is 1.
func ownersFor(active map[string]bool, targetID string, role Role) int {
	if role == RoleOwner && !active[targetID] {
		return len(active) + 1
	}
	return len(active)
}

// canonicalID returns the lower-case hyphenated form of a UUID, and false for a
// value that is not a UUID. No row has such an id, and the id columns are uuid
// on PostgreSQL, which would fail the query where SQLite matches nothing.
func canonicalID(id string) (string, bool) {
	return uuidspelling.Canonical(id)
}

// lockUsers takes the rows of the users a write refers to, before the write
// locks anything else: FOR KEY SHARE on PostgreSQL, in the order of the ids, in
// a statement of its own. A delete of a user locks that row first too, and only
// then do the organizations and their children follow, so a write and a delete
// of its user take turns: neither deadlocks, and nobody is given a membership
// while being deleted. A user who is not there, or is gone once the lock is
// granted, is ErrNotFound. SQLite has one writer at a time, so there it only
// looks the users up.
func lockUsers(ctx context.Context, idb bun.IDB, userIDs ...string) error {
	slices.Sort(userIDs)
	userIDs = slices.Compact(userIDs)
	query := idb.NewSelect().TableExpr("auth_users").Column("id").
		Where("id IN (?)", bun.In(userIDs)).
		Order("id")
	if idb.Dialect().Name() == dialect.PG {
		query = query.For("KEY SHARE")
	}
	var found []string
	if err := query.Scan(ctx, &found); err != nil {
		return err
	}
	if len(found) != len(userIDs) {
		return ErrNotFound
	}
	return nil
}

// requireID returns ErrNotFound when the table has no row with the id.
func requireID(ctx context.Context, idb bun.IDB, table, id string) error {
	var count int
	if err := idb.NewSelect().TableExpr(table).ColumnExpr("count(*)").Where("id = ?", id).Scan(ctx, &count); err != nil {
		return err
	}
	if count == 0 {
		return ErrNotFound
	}
	return nil
}

// SlugTaken reports whether any organization uses the slug.
func (store *Store) SlugTaken(ctx context.Context, slug string) (bool, error) {
	return slugTaken(ctx, store.db, slug)
}

func slugTaken(ctx context.Context, idb bun.IDB, slug string) (bool, error) {
	var count int
	err := idb.NewRaw("SELECT count(*) FROM orgs_organizations WHERE slug = ?", slug).Scan(ctx, &count)
	return count > 0, err
}

// AddMembership adds a user to an organization with a role. It returns
// ErrNotFound when there is no such organization or user. A user who is already
// a member makes it fail; callers that need "already a member" check first or
// run it in a transaction with the check.
func (store *Store) AddMembership(ctx context.Context, organizationID, userID string, role Role) error {
	if !role.Valid() {
		return fmt.Errorf("godjango orgs: invalid role %q", string(role))
	}
	organizationID, organizationOK := canonicalID(organizationID)
	userID, userOK := canonicalID(userID)
	if !organizationOK || !userOK {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		if err := lockUsers(ctx, tx, userID); err != nil {
			return err
		}
		if err := requireID(ctx, tx, "orgs_organizations", organizationID); err != nil {
			return err
		}
		_, err := tx.NewInsert().Model(&Membership{
			OrganizationID: organizationID,
			UserID:         userID,
			Role:           role,
			CreatedAt:      store.now(),
		}).Exec(ctx)
		return err
	})
}

// NewOrganization is what CreateOrganization needs.
type NewOrganization struct {
	// Name is stored as given; clean it with CleanName first.
	Name string
	// Slug is optional. Empty derives one from Name (S4a); a given slug must
	// satisfy S4 and be free.
	Slug string
	// OwnerID is the user who becomes the organization's owner.
	OwnerID string
}

// CreateOrganization creates a (non-personal) organization and its owner
// membership in one transaction. It returns ErrInvalidSlug or ErrSlugTaken for
// a bad explicit slug, and ErrNotFound when there is no user to own it.
func (store *Store) CreateOrganization(ctx context.Context, input NewOrganization) (*Organization, error) {
	ownerID, ok := canonicalID(input.OwnerID)
	if !ok {
		return nil, ErrNotFound
	}
	var organization *Organization
	err := store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		if err := lockUsers(ctx, tx, ownerID); err != nil {
			return err
		}
		created, err := createOrganization(ctx, tx, store.now(), createParams{
			Name:     input.Name,
			Slug:     input.Slug,
			SlugBase: SlugFromName(input.Name),
			OwnerID:  ownerID,
		})
		organization = created
		return err
	})
	if err != nil {
		return nil, err
	}
	return organization, nil
}

type createParams struct {
	Name           string
	Slug           string
	SlugBase       string
	OwnerID        string
	PersonalUserID *string
	// listTaken replaces slugsOfBase. Only tests set it, to stand in for a
	// transaction snapshot that cannot see the slugs concurrent creators took.
	listTaken func(ctx context.Context, idb bun.IDB, base string) (map[string]struct{}, error)
}

// slugSuffixDigits is how many digits of suffix slugsOfBase asks the database
// about: base-2 to base-999999. A base whose taken suffixes run past that is
// still allocated correctly, one retry per further taken suffix.
const slugSuffixDigits = 6

// slugsOfBase returns the slugs that can be taken candidates of base
// (S4a): base itself and everything that begins with base- (or, for a base
// cut to fit 50 characters, with the cut it has at each suffix length). It is
// one query whatever number of suffixes are taken. It may return more than
// the candidates, such as acme-corp for base acme; the caller only looks
// candidates up in the set. base comes from SlugFromName, so it holds nothing
// that LIKE treats as a wildcard.
//
// Every predicate has to be one an index serves, or allocating a slug reads
// every organization. On PostgreSQL that is slug LIKE 'prefix-%' on
// orgs_organizations_slug_pattern_idx (text_pattern_ops). SQLite does not use
// the UNIQUE index of slug for LIKE (its LIKE is case-insensitive, and that
// index is BINARY), so there the same prefix is a range on that index: slug >=
// 'prefix-' AND slug < 'prefix.', where '.' is the character after '-'. A
// range needs no wildcard escaping and matches exactly the strings that begin
// with 'prefix-' under BINARY comparison.
func slugsOfBase(ctx context.Context, idb bun.IDB, base string) (map[string]struct{}, error) {
	condition := "slug = ?"
	args := []any{base}
	rangeScan := idb.Dialect().Name() == dialect.SQLite
	seen := map[string]bool{}
	for digits := 1; digits <= slugSuffixDigits; digits++ {
		prefix := slugCut(base, digits)
		if seen[prefix] {
			continue
		}
		seen[prefix] = true
		if rangeScan {
			condition += " OR (slug >= ? AND slug < ?)"
			args = append(args, prefix+"-", prefix+".")
			continue
		}
		condition += " OR slug LIKE ?"
		args = append(args, prefix+"-%")
	}
	var slugs []string
	err := idb.NewSelect().
		TableExpr("orgs_organizations").
		Column("slug").
		Where(condition, args...).
		Scan(ctx, &slugs)
	if err != nil {
		return nil, err
	}
	taken := make(map[string]struct{}, len(slugs))
	for _, slug := range slugs {
		taken[slug] = struct{}{}
	}
	return taken, nil
}

// createOrganization inserts the organization and its owner membership.
//
// A given slug is inserted as it is: taken is ErrSlugTaken. A derived slug (S4a)
// is allocated like this: one query reads every taken candidate of the base,
// the lowest free suffix is tried, and a unique violation on the slug (another
// creator took that candidate first) adds the candidate to the taken set,
// re-reads the set, and tries the next free one. Each retry therefore moves to
// a candidate not tried before, whether or not the re-read sees the winner
// (under READ COMMITTED it does; the personal-organization hook runs in the
// auth store's transaction, whose isolation is not ours, so the loop cannot
// rely on it). There is no attempt cap: a free suffix exists, every failed
// attempt rules one out for good, so the loop ends with a slug unless the
// context is cancelled or the database fails for another reason.
//
// Each attempt runs in its own transaction, which on an existing transaction
// is a savepoint: a slug that loses a race fails that attempt only, so the
// caller's PostgreSQL transaction is not aborted.
func createOrganization(ctx context.Context, idb bun.IDB, now time.Time, params createParams) (*Organization, error) {
	organization := &Organization{
		ID:             uuid.NewString(),
		Name:           params.Name,
		PersonalUserID: params.PersonalUserID,
		CreatedAt:      now,
	}
	insert := func() error {
		// As a savepoint, Bun would pass the outer transaction's context here.
		return idb.RunInTx(ctx, txOptions(idb), func(_ context.Context, tx bun.Tx) error {
			if _, err := tx.NewInsert().Model(organization).Exec(ctx); err != nil {
				return err
			}
			_, err := tx.NewInsert().Model(&Membership{
				OrganizationID: organization.ID,
				UserID:         params.OwnerID,
				Role:           RoleOwner,
				CreatedAt:      now,
			}).Exec(ctx)
			return err
		})
	}

	if params.Slug != "" {
		if !ValidSlug(params.Slug) {
			return nil, ErrInvalidSlug
		}
		organization.Slug = params.Slug
		switch err := insert(); {
		case err == nil:
			return organization, nil
		case isSlugConflict(err):
			return nil, ErrSlugTaken
		default:
			return nil, err
		}
	}

	listTaken := params.listTaken
	if listTaken == nil {
		listTaken = slugsOfBase
	}
	taken, err := listTaken(ctx, idb, params.SlugBase)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		organization.Slug = lowestFreeSlug(params.SlugBase, taken)
		err := insert()
		switch {
		case err == nil:
			return organization, nil
		case !isSlugConflict(err):
			return nil, err
		}
		// Lost this candidate: it is taken, whether or not the next read
		// shows it. Then pick up whatever else was committed meanwhile.
		taken[organization.Slug] = struct{}{}
		fresh, err := listTaken(ctx, idb, params.SlugBase)
		if err != nil {
			return nil, err
		}
		for slug := range fresh {
			taken[slug] = struct{}{}
		}
	}
}

// isSlugConflict recognises the unique violation on orgs_organizations.slug on
// both dialects: PostgreSQL names the constraint
// orgs_organizations_slug_key, SQLite names the column.
func isSlugConflict(err error) bool {
	message := err.Error()
	return strings.Contains(message, "orgs_organizations_slug_key") ||
		strings.Contains(message, "orgs_organizations.slug")
}

// personalName is a personal organization's name: the username, cut to the
// 100 characters every organization name is limited to.
func personalName(username string) string {
	if utf8.RuneCountInString(username) <= nameMaxLength {
		return username
	}
	return string([]rune(username)[:nameMaxLength])
}
