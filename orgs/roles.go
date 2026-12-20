package orgs

import (
	"errors"
	"fmt"
	"strings"

	"github.com/bon5co/godjango/auth"
)

// Role is a member's role in one organization. The three roles are fixed.
type Role string

// RULING(Handler 2026-12-20): roles are fixed: owner, admin, member, each with a permission set.
const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Roles lists every role, most powerful first.
func Roles() []Role { return []Role{RoleOwner, RoleAdmin, RoleMember} }

// Valid reports whether the role is one of the three fixed roles.
func (role Role) Valid() bool {
	return role == RoleOwner || role == RoleAdmin || role == RoleMember
}

// ParseRole converts form input to a Role.
func ParseRole(value string) (Role, bool) {
	role := Role(value)
	return role, role.Valid()
}

// Rank orders roles for display: owner 0, admin 1, member 2, anything else last.
func (role Role) Rank() int {
	switch role {
	case RoleOwner:
		return 0
	case RoleAdmin:
		return 1
	case RoleMember:
		return 2
	default:
		return 3
	}
}

// The built-in organization permissions. They are fixed: a project adds its own
// permissions per role (RolePermissions) but cannot change these.
const (
	ViewOrganization   auth.Permission = "orgs.view_organization"
	ViewMember         auth.Permission = "orgs.view_member"
	ChangeOrganization auth.Permission = "orgs.change_organization"
	InviteMember       auth.Permission = "orgs.invite_member"
	RemoveMember       auth.Permission = "orgs.remove_member"
	ChangeMemberRole   auth.Permission = "orgs.change_member_role"
	DeleteOrganization auth.Permission = "orgs.delete_organization"
)

// builtinPermissions holds what each role adds on top of the role below it.
var builtinPermissions = map[Role][]auth.Permission{
	RoleMember: {ViewOrganization, ViewMember},
	RoleAdmin:  {ChangeOrganization, InviteMember, RemoveMember},
	RoleOwner:  {ChangeMemberRole, DeleteOrganization},
}

// RolePermissions is the project's application permissions per role. The sets
// are cumulative: an admin has every Member permission and an owner has every
// Admin permission, so list a permission once, at the lowest role that has it.
type RolePermissions struct {
	Member []auth.Permission
	Admin  []auth.Permission
	Owner  []auth.Permission
}

func (permissions RolePermissions) own(role Role) []auth.Permission {
	switch role {
	case RoleMember:
		return permissions.Member
	case RoleAdmin:
		return permissions.Admin
	case RoleOwner:
		return permissions.Owner
	default:
		return nil
	}
}

// ReservedAppLabel is the permission app label that belongs to this package;
// a project cannot declare permissions under it.
const ReservedAppLabel = "orgs"

// ValidateRoles reports every entry of permissions that is not in
// "app.codename" form or that uses the reserved "orgs" app label. The error
// names each bad entry and the role set it was declared in.
func ValidateRoles(permissions RolePermissions) error {
	var problems []error
	for _, role := range []Role{RoleMember, RoleAdmin, RoleOwner} {
		for _, permission := range permissions.own(role) {
			switch {
			case !permission.Valid():
				problems = append(problems, fmt.Errorf(
					"%s permission %q is not in app.codename form", role, string(permission),
				))
			case strings.HasPrefix(string(permission), ReservedAppLabel+"."):
				problems = append(problems, fmt.Errorf(
					"%s permission %q uses the reserved %q app label",
					role, string(permission), ReservedAppLabel,
				))
			}
		}
	}
	return errors.Join(problems...)
}

// Permissions returns the cumulative permission set of a role: the built-in
// permissions plus the project-declared ones, for that role and every role
// below it. An unknown role has none.
func Permissions(role Role, configured RolePermissions) map[auth.Permission]struct{} {
	set := make(map[auth.Permission]struct{})
	if !role.Valid() {
		return set
	}
	for _, level := range []Role{RoleMember, RoleAdmin, RoleOwner} {
		for _, permission := range builtinPermissions[level] {
			set[permission] = struct{}{}
		}
		for _, permission := range configured.own(level) {
			set[permission] = struct{}{}
		}
		if level == role {
			break
		}
	}
	return set
}

// Allowed reports whether a member with this role holds the permission. It is
// the single decision behind HasPermission and RequirePermission, and it
// consults nothing but its arguments: not the user's is_superuser, is_staff or
// global permissions.
func Allowed(role Role, permission auth.Permission, configured RolePermissions) bool {
	_, ok := Permissions(role, configured)[permission]
	return ok
}
