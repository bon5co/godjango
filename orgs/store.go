package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bon5co/godjango/database"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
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
func (store *Store) RunInTx(ctx context.Context, fn func(ctx context.Context, tx bun.IDB) error) error {
	return store.db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		return fn(ctx, tx)
	})
}

// OrganizationBySlug returns the organization with this slug, or ErrNotFound.
func (store *Store) OrganizationBySlug(ctx context.Context, slug string) (*Organization, error) {
	return organizationWhere(ctx, store.db, "slug = ?", slug)
}

// OrganizationByID returns the organization with this id, or ErrNotFound.
func (store *Store) OrganizationByID(ctx context.Context, id string) (*Organization, error) {
	return organizationWhere(ctx, store.db, "id = ?", id)
}

// PersonalOrganization returns a user's personal organization, or ErrNotFound.
func (store *Store) PersonalOrganization(ctx context.Context, userID string) (*Organization, error) {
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

// CountOwners returns how many owners the organization has.
func (store *Store) CountOwners(ctx context.Context, organizationID string) (int, error) {
	return countOwners(ctx, store.db, organizationID)
}

func countOwners(ctx context.Context, idb bun.IDB, organizationID string) (int, error) {
	var owners int
	err := idb.NewRaw(
		"SELECT count(*) FROM orgs_memberships WHERE organization_id = ? AND role = ?",
		organizationID, RoleOwner,
	).Scan(ctx, &owners)
	return owners, err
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

// AddMembership adds a user to an organization with a role. A user who is
// already a member makes it fail; callers that need "already a member" check
// first or run it in a transaction with the check.
func (store *Store) AddMembership(ctx context.Context, organizationID, userID string, role Role) error {
	if !role.Valid() {
		return fmt.Errorf("godjango orgs: invalid role %q", string(role))
	}
	_, err := store.db.NewInsert().Model(&Membership{
		OrganizationID: organizationID,
		UserID:         userID,
		Role:           role,
		CreatedAt:      store.now(),
	}).Exec(ctx)
	return err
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
// a bad explicit slug.
func (store *Store) CreateOrganization(ctx context.Context, input NewOrganization) (*Organization, error) {
	var organization *Organization
	err := store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		created, err := createOrganization(ctx, tx, store.now(), createParams{
			Name:     input.Name,
			Slug:     input.Slug,
			SlugBase: SlugFromName(input.Name),
			OwnerID:  input.OwnerID,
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
}

const slugInsertAttempts = 20

// createOrganization inserts the organization and its owner membership. Each
// attempt runs in its own transaction, which on an existing transaction is a
// savepoint: a slug that loses a race to a concurrent insert fails that
// attempt only, so the caller's PostgreSQL transaction is not aborted and the
// next attempt picks the next free slug.
func createOrganization(ctx context.Context, idb bun.IDB, now time.Time, params createParams) (*Organization, error) {
	organization := &Organization{
		ID:             uuid.NewString(),
		Name:           params.Name,
		PersonalUserID: params.PersonalUserID,
		CreatedAt:      now,
	}
	explicit := params.Slug != ""
	if explicit {
		if !ValidSlug(params.Slug) {
			return nil, ErrInvalidSlug
		}
		organization.Slug = params.Slug
	}
	for attempt := 0; attempt < slugInsertAttempts; attempt++ {
		if !explicit {
			slug, err := UniqueSlug(ctx, params.SlugBase, func(ctx context.Context, candidate string) (bool, error) {
				return slugTaken(ctx, idb, candidate)
			})
			if err != nil {
				return nil, err
			}
			organization.Slug = slug
		}
		err := idb.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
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
		switch {
		case err == nil:
			return organization, nil
		case !isSlugConflict(err):
			return nil, err
		case explicit:
			return nil, ErrSlugTaken
		}
	}
	return nil, errors.New("godjango orgs: could not find a free slug")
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
