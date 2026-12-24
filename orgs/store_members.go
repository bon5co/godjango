package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect"
)

// MemberFacts are the facts a role rule decides on, read inside the
// transaction that holds the organization's row lock, so they cannot change
// between the decision and the write.
type MemberFacts struct {
	Organization Organization
	// Actor is the member doing the action.
	Actor Membership
	// Target is the member the action is about. For leaving it is the actor.
	Target Membership
	// Owners is the number the last-owner rule counts: the owners whose account
	// is active, and the target itself when it is an owner, active or not. A
	// target that is an owner is the last one when Owners is 1.
	Owners int
}

// lastOwner reports whether taking the ownership from the target would leave
// the organization without an active owner.
func (facts MemberFacts) lastOwner() bool {
	return facts.Target.Role == RoleOwner && facts.Owners <= 1
}

// SelfAction reports whether the actor and the target are the same user.
func (facts MemberFacts) SelfAction() bool {
	return facts.Actor.UserID == facts.Target.UserID
}

// ActorRule is the actor as the role rules see them.
func (facts MemberFacts) ActorRule() RuleMember {
	return membersRuleMember(facts.Organization, facts.Actor)
}

// TargetRule is the target as the role rules see them.
func (facts MemberFacts) TargetRule() RuleMember {
	return membersRuleMember(facts.Organization, facts.Target)
}

func membersRuleMember(organization Organization, membership Membership) RuleMember {
	return RuleMember{
		Role: membership.Role,
		PersonalOwner: organization.PersonalUserID != nil &&
			*organization.PersonalUserID == membership.UserID,
	}
}

// ChangeMemberRole sets the target's role in one transaction that locks the
// rows of the actor's and the target's users (SELECT ... FOR KEY SHARE on
// PostgreSQL) and then the organization row (FOR UPDATE; SQLite has one
// connection, so its transactions already run one at a time). Under those locks
// it re-reads the actor, the target and the owner count, calls decide with
// them, and writes only when decide returns nil. Two concurrent demotions of
// the last two owners therefore cannot both pass the owner count.
//
// The last active owner is never demoted: that is ErrLastOwner, whatever
// decide says, and with no decide at all.
//
// decide's error is returned unchanged and nothing is written. ErrNotFound
// means the organization, the actor or the target is not there, as a member or
// as a user (a target id that is not a UUID is a target that is not there).
// Setting the role the target already has writes nothing.
func (store *Store) ChangeMemberRole(
	ctx context.Context,
	organizationID, actorID, targetID string,
	newRole Role,
	decide func(MemberFacts) error,
) error {
	return store.membersLocked(ctx, organizationID, actorID, targetID, decide,
		func(ctx context.Context, tx bun.IDB, facts MemberFacts) error {
			if !newRole.Valid() {
				return fmt.Errorf("godjango orgs: invalid role %q", string(newRole))
			}
			if facts.Target.Role == newRole {
				return nil
			}
			if facts.lastOwner() {
				return ErrLastOwner
			}
			result, err := tx.NewUpdate().
				Table("orgs_memberships").
				Set("role = ?", string(newRole)).
				Where("organization_id = ?", facts.Organization.ID).
				Where("user_id = ?", facts.Target.UserID).
				Exec(ctx)
			return membersExpectOneRow(result, err)
		})
}

// RemoveMember deletes the target's membership under the same locks and
// re-read as ChangeMemberRole. The last active owner is never removed
// (ErrLastOwner).
func (store *Store) RemoveMember(
	ctx context.Context,
	organizationID, actorID, targetID string,
	decide func(MemberFacts) error,
) error {
	return store.membersLocked(ctx, organizationID, actorID, targetID, decide, membersDelete)
}

// LeaveOrganization deletes the user's own membership under the same locks and
// re-read as ChangeMemberRole; the facts' actor and target are both the user.
// The last active owner cannot leave (ErrLastOwner).
func (store *Store) LeaveOrganization(
	ctx context.Context,
	organizationID, userID string,
	decide func(MemberFacts) error,
) error {
	return store.membersLocked(ctx, organizationID, userID, userID, decide, membersDelete)
}

func membersDelete(ctx context.Context, tx bun.IDB, facts MemberFacts) error {
	if facts.lastOwner() {
		return ErrLastOwner
	}
	result, err := tx.NewDelete().
		Table("orgs_memberships").
		Where("organization_id = ?", facts.Organization.ID).
		Where("user_id = ?", facts.Target.UserID).
		Exec(ctx)
	return membersExpectOneRow(result, err)
}

func membersExpectOneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("godjango orgs: membership write touched %d rows, want 1", affected)
	}
	return nil
}

// membersLocked is the one path every member-changing write takes: lock the
// two users' rows and then the organization row, read the facts through the
// transaction, let decide refuse, then write.
func (store *Store) membersLocked(
	ctx context.Context,
	organizationID, actorID, targetID string,
	decide func(MemberFacts) error,
	write func(ctx context.Context, tx bun.IDB, facts MemberFacts) error,
) error {
	actorID, ok := canonicalID(actorID)
	if !ok {
		return ErrNotFound
	}
	targetID, ok = canonicalID(targetID)
	if !ok {
		return ErrNotFound
	}
	organizationID, ok = canonicalID(organizationID)
	if !ok {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		// Removing and leaving write no reference to a user, but the delete of
		// a user can come to need the organization row after it has removed the
		// membership (it rechecks an invitation that names the user twice), so
		// they take the users first as well.
		if err := lockUsers(ctx, tx, actorID, targetID); err != nil {
			return err
		}
		facts := MemberFacts{}
		if err := store.lockOrganization(ctx, tx, organizationID, &facts.Organization); err != nil {
			return err
		}

		actor, err := membersMembership(ctx, tx, organizationID, actorID)
		if err != nil {
			return err
		}
		facts.Actor = *actor
		facts.Target = *actor
		if targetID != actorID {
			target, err := membersMembership(ctx, tx, organizationID, targetID)
			if err != nil {
				return err
			}
			facts.Target = *target
		}
		active, err := activeOwners(ctx, tx, organizationID)
		if err != nil {
			return err
		}
		facts.Owners = ownersFor(active, facts.Target.UserID, facts.Target.Role)

		if decide != nil {
			if err := decide(facts); err != nil {
				return err
			}
		}
		return write(ctx, tx, facts)
	})
}

func membersMembership(ctx context.Context, tx bun.IDB, organizationID, userID string) (*Membership, error) {
	membership := new(Membership)
	err := tx.NewSelect().
		Model(membership).
		Where("organization_id = ?", organizationID).
		Where("user_id = ?", userID).
		Scan(ctx)
	if err != nil {
		return nil, membersNotFound(err)
	}
	return membership, nil
}

func membersNotFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// lockOrganization reads the organization into organization and, on
// PostgreSQL, locks its row for the rest of the transaction. It returns
// ErrNotFound when there is no such organization.
//
// The lock is its own statement and comes before every read of the
// organization's children: everything the caller reads after it is read while it
// is held, so a concurrent change that committed before the lock was granted is
// visible (READ COMMITTED takes a fresh snapshot per statement, which RunInTx
// sets explicitly whatever the database default is, S3f). The order is user rows
// (lockUsers), then the organization row, then memberships and invitations
// (S26b).
func (store *Store) lockOrganization(
	ctx context.Context,
	tx bun.IDB,
	organizationID string,
	organization *Organization,
) error {
	query := tx.NewSelect().Model(organization).Where("id = ?", organizationID)
	if store.db.Dialect().Name() == dialect.PG {
		query = query.For("UPDATE")
	}
	return membersNotFound(query.Scan(ctx))
}

// errOwnerDeactivated is SetOwner's refusal of a deactivated user.
var errOwnerDeactivated = errors.New("godjango orgs: a deactivated user cannot be made an owner")

// SetOwner makes an active user an owner of the organization, whether or not
// the user was a member before. It needs no member doing it: it is how an
// operator names an owner for an organization that has nobody to do so. It
// returns ErrNotFound when there is no such organization or user, and an error
// for a deactivated user.
func (store *Store) SetOwner(ctx context.Context, organizationID, userID string) error {
	organizationID, organizationOK := canonicalID(organizationID)
	userID, userOK := canonicalID(userID)
	if !organizationOK || !userOK {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		if err := lockUsers(ctx, tx, userID); err != nil {
			return err
		}
		if err := store.lockOrganization(ctx, tx, organizationID, new(Organization)); err != nil {
			return err
		}
		var active bool
		if err := tx.NewSelect().TableExpr("auth_users").Column("is_active").
			Where("id = ?", userID).Scan(ctx, &active); err != nil {
			return membersNotFound(err)
		}
		if !active {
			return errOwnerDeactivated
		}
		_, err := tx.NewInsert().
			Model(&Membership{OrganizationID: organizationID, UserID: userID, Role: RoleOwner, CreatedAt: store.now()}).
			On("CONFLICT (organization_id, user_id) DO UPDATE").
			Set("role = EXCLUDED.role").
			Exec(ctx)
		return err
	})
}
