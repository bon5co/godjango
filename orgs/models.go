package orgs

import (
	"time"

	"github.com/uptrace/bun"
)

// Organization is a row of orgs_organizations.
type Organization struct {
	bun.BaseModel `bun:"table:orgs_organizations,alias:o"`

	ID   string `bun:"id,pk"`
	Name string `bun:"name,notnull"`
	Slug string `bun:"slug,notnull"`
	// PersonalUserID is set on a user's personal organization and nil on every
	// other one.
	PersonalUserID *string   `bun:"personal_user_id"`
	CreatedAt      time.Time `bun:"created_at,notnull"`
}

// IsPersonal reports whether this is some user's personal organization.
func (organization Organization) IsPersonal() bool {
	return organization.PersonalUserID != nil
}

// Membership is a row of orgs_memberships: one user's role in one
// organization.
type Membership struct {
	bun.BaseModel `bun:"table:orgs_memberships,alias:m"`

	OrganizationID string    `bun:"organization_id,pk"`
	UserID         string    `bun:"user_id,pk"`
	Role           Role      `bun:"role,notnull"`
	CreatedAt      time.Time `bun:"created_at,notnull"`
}

// Invitation is a row of orgs_invitations. Only the SHA-256 of the bearer
// token is stored.
type Invitation struct {
	bun.BaseModel `bun:"table:orgs_invitations,alias:i"`

	ID             string     `bun:"id,pk"`
	OrganizationID string     `bun:"organization_id,notnull"`
	Email          string     `bun:"email,notnull"`
	Role           Role       `bun:"role,notnull"`
	TokenHash      string     `bun:"token_hash,notnull"`
	InvitedByID    *string    `bun:"invited_by_id"`
	CreatedAt      time.Time  `bun:"created_at,notnull"`
	ExpiresAt      time.Time  `bun:"expires_at,notnull"`
	AcceptedAt     *time.Time `bun:"accepted_at"`
	AcceptedByID   *string    `bun:"accepted_by_id"`
	RevokedAt      *time.Time `bun:"revoked_at"`
}

// UserMembership is one entry of a user's organization list.
type UserMembership struct {
	Organization Organization
	Role         Role
	JoinedAt     time.Time
}

// Member is one row of an organization's member list.
type Member struct {
	UserID   string
	Username string
	Email    string
	Role     Role
	JoinedAt time.Time
}
