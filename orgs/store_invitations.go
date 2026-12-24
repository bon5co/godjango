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
	organizationID, ok := canonicalID(input.OrganizationID)
	if !ok {
		return nil, "", ErrNotFound
	}
	inviterID := input.InvitedByID
	if inviterID != "" {
		if inviterID, ok = canonicalID(inviterID); !ok {
			return nil, "", ErrNotFound
		}
	}
	token, err := invitationsNewToken()
	if err != nil {
		return nil, "", err
	}
	now := input.Now.UTC()
	invitation := &Invitation{
		ID:             uuid.NewString(),
		OrganizationID: organizationID,
		Email:          input.Email,
		Role:           input.Role,
		TokenHash:      invitationsHashToken(token),
		CreatedAt:      now,
		ExpiresAt:      now.Add(InvitationLifetime),
	}
	if inviterID != "" {
		invitation.InvitedByID = &inviterID
	}
	err = store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		// The inviter's row comes before every other lock (lockUsers).
		if inviterID != "" {
			if err := lockUsers(ctx, tx, inviterID); err != nil {
				return err
			}
		}
		// Lock the organization row so two invitations for one email, made at
		// the same moment, cannot both survive: the second waits here, then
		// sees and revokes the first. SQLite has a single writer already. After
		// the user rows, the organization row is the first lock of every write
		// that hangs off it (S26b): an accept takes it FOR SHARE, which waits
		// for this NO KEY UPDATE, so a create and an accept of the link it
		// replaces take turns instead of racing on the invitation row. Under
		// READ COMMITTED, which RunInTx sets (S3f), the reads below see what the
		// previous holder of the lock committed.
		lock := tx.NewSelect().Model((*Organization)(nil)).Column("id").Where("id = ?", organizationID)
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
			Where("organization_id = ?", organizationID).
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
// accepted, not revoked and not expired at now and whose inviter could still
// issue them (S26a), newest first.
func (store *Store) PendingInvitations(ctx context.Context, organizationID string, now time.Time) ([]PendingInvitation, error) {
	organizationID, ok := canonicalID(organizationID)
	if !ok {
		return []PendingInvitation{}, nil
	}
	var candidates []Invitation
	err := store.db.NewSelect().Model(&candidates).
		Where("organization_id = ?", organizationID).
		Where(invitationsPendingCondition, now.UTC()).
		Scan(ctx)
	if err != nil {
		return nil, err
	}
	invitations, err := invitationsKeepIssuable(ctx, store.db, organizationID, candidates)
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
	organizationID, organizationOK := canonicalID(organizationID)
	invitationID, invitationOK := canonicalID(invitationID)
	if !organizationOK || !invitationOK {
		return ErrNotFound
	}
	// One conditional UPDATE, in RunInTx so that it runs at READ COMMITTED on
	// PostgreSQL whatever default_transaction_isolation is (S3f): an accept that
	// commits first leaves the update with no pending row to match (404), where
	// REPEATABLE READ and SERIALIZABLE would fail it with 40001.
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		result, err := tx.NewUpdate().Model((*Invitation)(nil)).
			Set("revoked_at = ?", now.UTC()).
			Where("id = ?", invitationID).
			Where("organization_id = ?", organizationID).
			Where(invitationsPendingCondition, now.UTC()).
			Exec(ctx)
		if err != nil {
			return err
		}
		return invitationsRequireOneRow(result)
	})
}

// InvitationByToken returns the valid invitation the token belongs to, with
// its organization. An unknown, revoked, accepted or expired token, a token
// whose inviter could no longer issue it (S26a), and anything that cannot be a
// token, is ErrNotFound: callers cannot tell those apart, and neither can a
// visitor. The row is found by the hash of the token.
func (store *Store) InvitationByToken(ctx context.Context, token string, now time.Time) (*InvitationDetail, error) {
	if !invitationsTokenShape(token) {
		return nil, ErrNotFound
	}
	return invitationsDetail(ctx, store.db, token, now.UTC())
}

// invitationsDetail is the pending invitation the token belongs to, with its
// organization, or ErrNotFound when there is none or its inviter could no
// longer issue it.
func invitationsDetail(ctx context.Context, idb bun.IDB, token string, now time.Time) (*InvitationDetail, error) {
	invitation := new(Invitation)
	query := idb.NewSelect().Model(invitation).
		Where("token_hash = ?", invitationsHashToken(token)).
		Where(invitationsPendingCondition, now)
	if err := query.Scan(ctx); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	issuable, err := invitationsKeepIssuable(ctx, idb, invitation.OrganizationID, []Invitation{*invitation})
	if err != nil {
		return nil, err
	}
	if len(issuable) == 0 {
		return nil, ErrNotFound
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
// Lock order (S26b): the accepting user's row (FOR KEY SHARE on PostgreSQL),
// then the organization row (FOR SHARE), then the invitation row. A delete of
// the user takes them in that order, and DeleteOrganization and every members
// write lock the organization before anything that hangs off it. An accept
// racing the deletion of its organization therefore waits for it and finds the
// organization gone (ErrNotFound), or finishes first and the delete waits for
// it. The share lock conflicts with the FOR UPDATE a members write takes, so
// the check that the inviter could still issue the invitation (S26a) cannot
// race a removal of the inviter.
//
// The claim is a single conditional UPDATE, so two accepts of one token at the
// same moment cannot both succeed: the second finds the row already accepted
// and gets ErrNotFound, as does any token that is unknown, revoked, accepted,
// expired or no longer issuable. A failure after the claim rolls the claim
// back with it.
func (store *Store) AcceptInvitation(ctx context.Context, token, userID string, now time.Time) (*Organization, error) {
	userID, ok := canonicalID(userID)
	if !ok || !invitationsTokenShape(token) {
		return nil, ErrNotFound
	}
	now = now.UTC()
	var organization *Organization
	err := store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		if err := lockUsers(ctx, tx, userID); err != nil {
			return err
		}
		// Which organization the token is for, read without a lock: the
		// invitation row only gains its organization at creation.
		var organizationID string
		if err := tx.NewSelect().Model((*Invitation)(nil)).Column("organization_id").
			Where("token_hash = ?", invitationsHashToken(token)).
			Scan(ctx, &organizationID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		lock := tx.NewSelect().Model((*Organization)(nil)).Column("id").Where("id = ?", organizationID)
		if store.db.Dialect().Name() == dialect.PG {
			lock = lock.For("SHARE")
		}
		var locked string
		if err := lock.Scan(ctx, &locked); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		// Everything below is read after the lock is held.
		detail, err := invitationsDetail(ctx, tx, token, now)
		if err != nil {
			return err
		}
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

// invitationsKeepIssuable returns the invitations of the organization whose
// inviter could still issue them (S26a), in their order. An invitation is
// issuable while its inviter has an active account, is still a member of the
// organization, holds orgs.invite_member and, for an owner invitation, is still
// an owner (CanInviteWithRole, the rule that applied when it was created), and
// it is not issuable when its inviter is unknown (invited_by_id NULL, which is
// what deleting the inviter's user does). A deactivated inviter who is active
// again makes the invitation usable again while it has not expired. One query
// reads the inviters' roles.
func invitationsKeepIssuable(ctx context.Context, idb bun.IDB, organizationID string, invitations []Invitation) ([]Invitation, error) {
	var inviterIDs []string
	for _, invitation := range invitations {
		if invitation.InvitedByID != nil {
			inviterIDs = append(inviterIDs, *invitation.InvitedByID)
		}
	}
	roles := map[string]Role{}
	if len(inviterIDs) > 0 {
		var rows []struct {
			UserID string `bun:"user_id"`
			Role   Role   `bun:"role"`
		}
		if err := idb.NewSelect().TableExpr("orgs_memberships AS m").
			Join("JOIN auth_users AS u ON u.id = m.user_id").
			ColumnExpr("m.user_id, m.role").
			Where("m.organization_id = ?", organizationID).
			Where("m.user_id IN (?)", bun.In(inviterIDs)).
			Where("u.is_active = ?", true).
			Scan(ctx, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			roles[row.UserID] = row.Role
		}
	}
	kept := make([]Invitation, 0, len(invitations))
	for _, invitation := range invitations {
		if invitation.InvitedByID == nil {
			continue
		}
		inviterRole, member := roles[*invitation.InvitedByID]
		if member && CanInviteWithRole(inviterRole, invitation.Role) == nil {
			kept = append(kept, invitation)
		}
	}
	return kept, nil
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
