package orgs

import "errors"

// The rule helpers below decide the role rules S3b-S3e as pure functions of
// the facts they are given. Handlers look the facts up, call a helper, and map
// the result: ErrNotAllowed is a 403 permission_denied, every other error is a
// 422 whose message is the error's text.
//
// Precedence is fixed so an outcome never depends on which check a caller ran
// first: the actor's permission, then what the actor may do to that target
// (403), then the personal-owner rule, then the last-owner rule (422).

// ErrNotAllowed means the actor may not do this at all.
var ErrNotAllowed = errors.New("permission denied")

// Rule violations that re-render a form with 422. The text is shown verbatim.
var (
	ErrInvalidRole          = errors.New("Select a valid role.")
	ErrLastOwner            = errors.New("An organization must keep at least one owner.")
	ErrPersonalOwnerRole    = errors.New("The personal owner's role cannot change.")
	ErrPersonalOwnerRemoval = errors.New("The personal owner cannot be removed.")
	ErrPersonalLeave        = errors.New("You cannot leave your personal organization.")
	ErrPersonalDelete       = errors.New("A personal organization cannot be deleted.")
)

// RuleMember is a member as the rules see them.
type RuleMember struct {
	Role Role
	// PersonalOwner is true for the personal user of a personal organization.
	PersonalOwner bool
}

// CanInviteWithRole decides whether actor may invite someone as role: only an
// owner grants the owner role (S3b).
func CanInviteWithRole(actor, role Role) error {
	if !role.Valid() {
		return ErrInvalidRole
	}
	if !Allowed(actor, InviteMember, RolePermissions{}) {
		return ErrNotAllowed
	}
	if role == RoleOwner && actor != RoleOwner {
		return ErrNotAllowed
	}
	return nil
}

// CanChangeRole decides whether actor may set target's role to newRole, given
// the number of owners the last-owner rule counts (MemberFacts.Owners). Setting
// a role a member already has changes nothing and is allowed.
func CanChangeRole(actor Role, target RuleMember, newRole Role, owners int) error {
	if !newRole.Valid() {
		return ErrInvalidRole
	}
	if !Allowed(actor, ChangeMemberRole, RolePermissions{}) {
		return ErrNotAllowed
	}
	if (newRole == RoleOwner || target.Role == RoleOwner) && actor != RoleOwner {
		return ErrNotAllowed
	}
	if newRole == target.Role {
		return nil
	}
	if target.PersonalOwner {
		return ErrPersonalOwnerRole
	}
	if target.Role == RoleOwner && owners <= 1 {
		return ErrLastOwner
	}
	return nil
}

// CanRemove decides whether actor may remove target from the organization.
// self is true when actor and target are the same user: that goes through
// leaving, never through removal.
func CanRemove(actor Role, self bool, target RuleMember, owners int) error {
	if !Allowed(actor, RemoveMember, RolePermissions{}) || self {
		return ErrNotAllowed
	}
	if actor != RoleOwner && target.Role != RoleMember {
		return ErrNotAllowed
	}
	if target.PersonalOwner {
		return ErrPersonalOwnerRemoval
	}
	if target.Role == RoleOwner && owners <= 1 {
		return ErrLastOwner
	}
	return nil
}

// CanLeave decides whether a member may leave the organization.
func CanLeave(self RuleMember, owners int) error {
	if self.PersonalOwner {
		return ErrPersonalLeave
	}
	if self.Role == RoleOwner && owners <= 1 {
		return ErrLastOwner
	}
	return nil
}

// CanDelete decides whether actor may delete the organization.
func CanDelete(actor Role, personal bool) error {
	if !Allowed(actor, DeleteOrganization, RolePermissions{}) {
		return ErrNotAllowed
	}
	if personal {
		return ErrPersonalDelete
	}
	return nil
}
