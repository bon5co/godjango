package orgs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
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
	// Owners is how many owners the organization has right now.
	Owners int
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

// ChangeMemberRole sets the target's role in one transaction that first locks
// the organization row (SELECT ... FOR UPDATE on PostgreSQL; SQLite has one
// connection, so its transactions already run one at a time). Under that lock
// it re-reads the actor, the target and the owner count, calls decide with
// them, and writes only when decide returns nil. Two concurrent demotions of
// the last two owners therefore cannot both pass the owner count.
//
// decide's error is returned unchanged and nothing is written. ErrNotFound
// means the organization, the actor or the target is not there (a target id
// that is not a UUID is a target that is not there). Setting the role the
// target already has writes nothing.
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
			result, err := tx.NewUpdate().
				Table("orgs_memberships").
				Set("role = ?", string(newRole)).
				Where("organization_id = ?", facts.Organization.ID).
				Where("user_id = ?", facts.Target.UserID).
				Exec(ctx)
			return membersExpectOneRow(result, err)
		})
}

// RemoveMember deletes the target's membership under the same lock and
// re-read as ChangeMemberRole.
func (store *Store) RemoveMember(
	ctx context.Context,
	organizationID, actorID, targetID string,
	decide func(MemberFacts) error,
) error {
	return store.membersLocked(ctx, organizationID, actorID, targetID, decide, membersDelete)
}

// LeaveOrganization deletes the user's own membership under the same lock and
// re-read as ChangeMemberRole; the facts' actor and target are both the user.
func (store *Store) LeaveOrganization(
	ctx context.Context,
	organizationID, userID string,
	decide func(MemberFacts) error,
) error {
	return store.membersLocked(ctx, organizationID, userID, userID, decide, membersDelete)
}

func membersDelete(ctx context.Context, tx bun.IDB, facts MemberFacts) error {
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
// organization row, read the facts through the transaction, let decide refuse,
// then write.
func (store *Store) membersLocked(
	ctx context.Context,
	organizationID, actorID, targetID string,
	decide func(MemberFacts) error,
	write func(ctx context.Context, tx bun.IDB, facts MemberFacts) error,
) error {
	actorID, ok := membersCanonicalID(actorID)
	if !ok {
		return ErrNotFound
	}
	targetID, ok = membersCanonicalID(targetID)
	if !ok {
		return ErrNotFound
	}
	organizationID, ok = membersCanonicalID(organizationID)
	if !ok {
		return ErrNotFound
	}
	return store.RunInTx(ctx, func(ctx context.Context, tx bun.IDB) error {
		facts := MemberFacts{}

		// The lock is its own statement and comes first: everything below is
		// read after it is held, so a concurrent change that committed before
		// the lock was granted is visible (READ COMMITTED takes a fresh
		// snapshot per statement, which RunInTx sets explicitly whatever the
		// database default is, S3f). It is also the organization row first,
		// before any membership or invitation row, the order DeleteOrganization
		// and AcceptInvitation use (S26b).
		query := tx.NewSelect().Model(&facts.Organization).Where("id = ?", organizationID)
		if store.db.Dialect().Name() == dialect.PG {
			query = query.For("UPDATE")
		}
		if err := query.Scan(ctx); err != nil {
			return membersNotFound(err)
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
		if facts.Owners, err = countOwners(ctx, tx, organizationID); err != nil {
			return err
		}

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

// membersCanonicalID returns the lower-case hyphenated form of a UUID. A value
// that is not a UUID is reported as such: the id columns are uuid on
// PostgreSQL, which would fail the query rather than match nothing.
func membersCanonicalID(id string) (string, bool) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return "", false
	}
	return parsed.String(), true
}
