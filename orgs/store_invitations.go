package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// InvitationLifetime is how long an invitation stays valid after it is
// created.
const InvitationLifetime = 7 * 24 * time.Hour

// NewInvitation is what CreateInvitation needs.
type NewInvitation struct {
	OrganizationID string
	// Email is where the invitation is delivered. It is stored as given;
	// clean it first.
	Email string
	Role  Role
	// InvitedByID is the inviting user, empty when there is none.
	InvitedByID string
	// Now is the creation time. The invitation expires InvitationLifetime
	// later.
	Now time.Time
}

// PendingInvitation is one row of an organization's pending invitation list.
type PendingInvitation struct {
	Invitation Invitation
	// InvitedByUsername is the inviter's username, empty when the inviter no
	// longer exists.
	InvitedByUsername string
}

// InvitationDetail is a valid invitation with the organization it is for.
type InvitationDetail struct {
	Invitation   Invitation
	Organization Organization
}

// invitationsPendingCondition is the condition a row must meet to be a pending invitation: not
// accepted, not revoked and not expired at now.
const invitationsPendingCondition = "accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?"

// CreateInvitation creates an invitation and returns it with its raw token.
// The token is returned once and stored nowhere: the row holds only its
// SHA-256. In the same transaction it revokes every pending invitation of the
// organization for the same email, compared case-insensitively, so one person
// never has two live links into one organization.
func (store *Store) CreateInvitation(ctx context.Context, input NewInvitation) (*Invitation, string, error) {
	if !input.Role.Valid() {
		return nil, "", fmt.Errorf("godjango orgs: invalid role %q", string(input.Role))
	}
	token, err := invitationsNewToken()
	if err != nil {
		return nil, "", err
	}
	now := input.Now.UTC()
	invitation := &Invitation{
		ID:             uuid.NewString(),
		OrganizationID: input.OrganizationID,
		Email:          input.Email,
		Role:           input.Role,
		TokenHash:      invitationsHashToken(token),
		CreatedAt:      now,
		ExpiresAt:      now.Add(InvitationLifetime),
	}
	if input.InvitedByID != "" {
		invitedBy := input.InvitedByID
		invitation.InvitedByID = &invitedBy
	}
	err = store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		// Lock the organization row so two invitations for one email, made at
		// the same moment, cannot both survive: the second waits here, then
		// sees and revokes the first. SQLite has a single writer already. The
		// lock is NO KEY UPDATE, which does not conflict with the FOR KEY SHARE
		// a concurrent accept takes through the membership's foreign key.
		lock := tx.NewSelect().Model((*Organization)(nil)).Column("id").Where("id = ?", input.OrganizationID)
		if store.db.Dialect().Name() == dialect.PG {
			lock = lock.For("NO KEY UPDATE")
		}
		var locked string
		if err := lock.Scan(ctx, &locked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		var live []Invitation
		if err := tx.NewSelect().Model(&live).
			Where("organization_id = ?", input.OrganizationID).
			Where(invitationsPendingCondition, now).
			Scan(ctx); err != nil {
			return err
		}
		var superseded []string
		for _, earlier := range live {
			if strings.EqualFold(earlier.Email, input.Email) {
				superseded = append(superseded, earlier.ID)
			}
		}
		if len(superseded) > 0 {
			if _, err := tx.NewUpdate().Model((*Invitation)(nil)).
				Set("revoked_at = ?", now).
				Where("id IN (?)", bun.In(superseded)).
				Where(invitationsPendingCondition, now).
				Exec(ctx); err != nil {
				return err
			}
		}
		_, err := tx.NewInsert().Model(invitation).Exec(ctx)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return invitation, token, nil
}

// PendingInvitations lists the organization's invitations that are not
// accepted, not revoked and not expired at now, newest first.
func (store *Store) PendingInvitations(ctx context.Context, organizationID string, now time.Time) ([]PendingInvitation, error) {
	var invitations []Invitation
	err := store.db.NewSelect().Model(&invitations).
		Where("organization_id = ?", organizationID).
		Where(invitationsPendingCondition, now.UTC()).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	usernames := map[string]string{}
	var inviterIDs []string
	for _, invitation := range invitations {
		if invitation.InvitedByID != nil {
			inviterIDs = append(inviterIDs, *invitation.InvitedByID)
		}
	}
	if len(inviterIDs) > 0 {
		var rows []struct {
			ID       string `bun:"id"`
			Username string `bun:"username"`
		}
		if err := store.db.NewSelect().TableExpr("auth_users").
			ColumnExpr("id, username").
			Where("id IN (?)", bun.In(inviterIDs)).
			Scan(ctx, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			usernames[row.ID] = row.Username
		}
	}
	pending := make([]PendingInvitation, 0, len(invitations))
	for _, invitation := range invitations {
		entry := PendingInvitation{Invitation: invitation}
		if invitation.InvitedByID != nil {
			entry.InvitedByUsername = usernames[*invitation.InvitedByID]
		}
		pending = append(pending, entry)
	}
	// Sorted here, as the other lists are, so SQLite and PostgreSQL agree on
	// ties whatever the collation.
	sort.SliceStable(pending, func(i, j int) bool {
		left, right := pending[i].Invitation, pending[j].Invitation
		if !left.CreatedAt.Equal(right.CreatedAt) {
			return left.CreatedAt.After(right.CreatedAt)
		}
		return left.ID < right.ID
	})
	return pending, nil
}

// RevokeInvitation revokes a pending invitation of the organization. It
// returns ErrNotFound when no pending invitation of that organization has the
// id: another organization's invitation, one already accepted, revoked or
// expired, or an id that is not a UUID.
func (store *Store) RevokeInvitation(ctx context.Context, organizationID, invitationID string, now time.Time) error {
	parsed, err := uuid.Parse(invitationID)
	if err != nil {
		return ErrNotFound
	}
	result, err := store.db.NewUpdate().Model((*Invitation)(nil)).
		Set("revoked_at = ?", now.UTC()).
		Where("id = ?", parsed.String()).
		Where("organization_id = ?", organizationID).
		Where(invitationsPendingCondition, now.UTC()).
		Exec(ctx)
	if err != nil {
		return err
	}
	return invitationsRequireOneRow(result)
}

// InvitationByToken returns the valid invitation the token belongs to, with
// its organization. An unknown, revoked, accepted or expired token, and
// anything that cannot be a token, is ErrNotFound: callers cannot tell those
// apart, and neither can a visitor. The row is found by the hash of the token.
func (store *Store) InvitationByToken(ctx context.Context, token string, now time.Time) (*InvitationDetail, error) {
	if !invitationsTokenShape(token) {
		return nil, ErrNotFound
	}
	return invitationsDetail(ctx, store.db, token, now.UTC(), false)
}

func invitationsDetail(ctx context.Context, idb bun.IDB, token string, now time.Time, accepted bool) (*InvitationDetail, error) {
	invitation := new(Invitation)
	query := idb.NewSelect().Model(invitation).Where("token_hash = ?", invitationsHashToken(token))
	if !accepted {
		query = query.Where(invitationsPendingCondition, now)
	}
	if err := query.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	organization, err := organizationWhere(ctx, idb, "id = ?", invitation.OrganizationID)
	if err != nil {
		return nil, err
	}
	return &InvitationDetail{Invitation: *invitation, Organization: *organization}, nil
}

// AcceptInvitation accepts the invitation for the user in one transaction:
// it claims the invitation (sets accepted_at and accepted_by_id) only while it
// is still pending, then creates the user's membership with the invitation's
// role. A user who is already a member keeps the role they have: the
// invitation is still marked accepted and nothing else changes. It returns the
// organization.
//
// The claim is a single conditional UPDATE, so two accepts of one token at the
// same moment cannot both succeed: the second finds the row already accepted
// and gets ErrNotFound, as does any token that is unknown, revoked, accepted
// or expired. A failure after the claim rolls the claim back with it.
func (store *Store) AcceptInvitation(ctx context.Context, token, userID string, now time.Time) (*Organization, error) {
	if !invitationsTokenShape(token) {
		return nil, ErrNotFound
	}
	now = now.UTC()
	var organization *Organization
	err := store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		claimed, err := tx.NewUpdate().Model((*Invitation)(nil)).
			Set("accepted_at = ?", now).
			Set("accepted_by_id = ?", userID).
			Where("token_hash = ?", invitationsHashToken(token)).
			Where(invitationsPendingCondition, now).
			Exec(ctx)
		if err != nil {
			return err
		}
		if err := invitationsRequireOneRow(claimed); err != nil {
			return err
		}
		detail, err := invitationsDetail(ctx, tx, token, now, true)
		if err != nil {
			return err
		}
		if _, err := tx.NewInsert().Model(&Membership{
			OrganizationID: detail.Organization.ID,
			UserID:         userID,
			Role:           detail.Invitation.Role,
			CreatedAt:      now,
		}).On("CONFLICT (organization_id, user_id) DO NOTHING").Exec(ctx); err != nil {
			return err
		}
		organization = &detail.Organization
		return nil
	})
	if err != nil {
		return nil, err
	}
	return organization, nil
}

// invitationsRequireOneRow turns an UPDATE that touched no row into ErrNotFound.
func invitationsRequireOneRow(result sql.Result) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}
