package orgs

import (
	"errors"
	"testing"
)

func personal(role Role) RuleMember { return RuleMember{Role: role, PersonalOwner: true} }
func plain(role Role) RuleMember    { return RuleMember{Role: role} }

func TestCanInviteWithRole(t *testing.T) {
	for _, test := range []struct {
		name  string
		actor Role
		role  Role
		want  error
	}{
		{"owner invites owner", RoleOwner, RoleOwner, nil},
		{"owner invites admin", RoleOwner, RoleAdmin, nil},
		{"owner invites member", RoleOwner, RoleMember, nil},
		{"admin invites admin", RoleAdmin, RoleAdmin, nil},
		{"admin invites member", RoleAdmin, RoleMember, nil},
		{"admin cannot invite an owner (S3b)", RoleAdmin, RoleOwner, ErrNotAllowed},
		{"member cannot invite at all", RoleMember, RoleMember, ErrNotAllowed},
		{"member cannot invite an owner", RoleMember, RoleOwner, ErrNotAllowed},
		{"unknown actor cannot invite", Role("guest"), RoleMember, ErrNotAllowed},
		{"invalid role", RoleOwner, Role("guest"), ErrInvalidRole},
		{"invalid role wins over a refused actor", RoleMember, Role("guest"), ErrInvalidRole},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanInviteWithRole(test.actor, test.role); !errors.Is(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestCanChangeRole(t *testing.T) {
	for _, test := range []struct {
		name   string
		actor  Role
		target RuleMember
		to     Role
		owners int
		want   error
	}{
		{"owner promotes member to admin", RoleOwner, plain(RoleMember), RoleAdmin, 1, nil},
		{"owner demotes admin to member", RoleOwner, plain(RoleAdmin), RoleMember, 1, nil},
		{"owner promotes member to owner", RoleOwner, plain(RoleMember), RoleOwner, 1, nil},
		{"owner demotes a second owner", RoleOwner, plain(RoleOwner), RoleAdmin, 2, nil},
		{"setting the same role changes nothing", RoleOwner, plain(RoleAdmin), RoleAdmin, 1, nil},
		{"admin cannot change roles at all", RoleAdmin, plain(RoleMember), RoleAdmin, 1, ErrNotAllowed},
		{"admin cannot grant owner (S3b)", RoleAdmin, plain(RoleMember), RoleOwner, 1, ErrNotAllowed},
		{"admin cannot demote an owner (S3b)", RoleAdmin, plain(RoleOwner), RoleMember, 2, ErrNotAllowed},
		{"member cannot change roles", RoleMember, plain(RoleMember), RoleAdmin, 1, ErrNotAllowed},
		{"last owner cannot be demoted (S3d)", RoleOwner, plain(RoleOwner), RoleAdmin, 1, ErrLastOwner},
		{"last owner cannot be demoted to member (S3d)", RoleOwner, plain(RoleOwner), RoleMember, 1, ErrLastOwner},
		{"zero owners counts as the last", RoleOwner, plain(RoleOwner), RoleAdmin, 0, ErrLastOwner},
		{"last owner keeping the role is fine", RoleOwner, plain(RoleOwner), RoleOwner, 1, nil},
		{"personal owner cannot be demoted (S3e)", RoleOwner, personal(RoleOwner), RoleAdmin, 2, ErrPersonalOwnerRole},
		{"personal owner demotion beats the last-owner message", RoleOwner, personal(RoleOwner), RoleMember, 1, ErrPersonalOwnerRole},
		{"personal owner keeping owner is a no-op", RoleOwner, personal(RoleOwner), RoleOwner, 1, nil},
		{"another owner of a personal org can be demoted", RoleOwner, plain(RoleOwner), RoleMember, 2, nil},
		{"invalid role", RoleOwner, plain(RoleMember), Role("guest"), 1, ErrInvalidRole},
		{"invalid role wins over a refused actor", RoleAdmin, plain(RoleMember), Role("guest"), 1, ErrInvalidRole},
		{"refused actor wins over the personal rule", RoleAdmin, personal(RoleOwner), RoleMember, 1, ErrNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanChangeRole(test.actor, test.target, test.to, test.owners); !errors.Is(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestCanRemove(t *testing.T) {
	for _, test := range []struct {
		name   string
		actor  Role
		self   bool
		target RuleMember
		owners int
		want   error
	}{
		{"owner removes member", RoleOwner, false, plain(RoleMember), 1, nil},
		{"owner removes admin", RoleOwner, false, plain(RoleAdmin), 1, nil},
		{"owner removes another owner", RoleOwner, false, plain(RoleOwner), 2, nil},
		{"admin removes member (S3c)", RoleAdmin, false, plain(RoleMember), 1, nil},
		{"admin cannot remove admin (S3c)", RoleAdmin, false, plain(RoleAdmin), 1, ErrNotAllowed},
		{"admin cannot remove owner (S3c)", RoleAdmin, false, plain(RoleOwner), 2, ErrNotAllowed},
		{"member cannot remove anyone", RoleMember, false, plain(RoleMember), 1, ErrNotAllowed},
		{"removing oneself goes through leave", RoleOwner, true, plain(RoleMember), 1, ErrNotAllowed},
		{"an admin removing themself is refused too", RoleAdmin, true, plain(RoleAdmin), 1, ErrNotAllowed},
		{"personal owner cannot be removed (S3e)", RoleOwner, false, personal(RoleOwner), 2, ErrPersonalOwnerRemoval},
		{"admin removing the personal owner is a 403, not a 422", RoleAdmin, false, personal(RoleOwner), 2, ErrNotAllowed},
		{"personal owner removing themself is refused as self", RoleOwner, true, personal(RoleOwner), 1, ErrNotAllowed},
		{"last owner cannot be removed (S3d)", RoleOwner, false, plain(RoleOwner), 1, ErrLastOwner},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanRemove(test.actor, test.self, test.target, test.owners); !errors.Is(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestCanLeave(t *testing.T) {
	for _, test := range []struct {
		name   string
		self   RuleMember
		owners int
		want   error
	}{
		{"member leaves", plain(RoleMember), 1, nil},
		{"admin leaves", plain(RoleAdmin), 1, nil},
		{"owner leaves when another owner remains", plain(RoleOwner), 2, nil},
		{"last owner cannot leave (S3d)", plain(RoleOwner), 1, ErrLastOwner},
		{"personal owner cannot leave (S3e)", personal(RoleOwner), 1, ErrPersonalLeave},
		{"personal owner cannot leave even with other owners", personal(RoleOwner), 3, ErrPersonalLeave},
		{"a second owner of a personal organization can leave", plain(RoleOwner), 2, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanLeave(test.self, test.owners); !errors.Is(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestCanDelete(t *testing.T) {
	for _, test := range []struct {
		name     string
		actor    Role
		personal bool
		want     error
	}{
		{"owner deletes an ordinary organization", RoleOwner, false, nil},
		{"owner cannot delete a personal organization (S3e)", RoleOwner, true, ErrPersonalDelete},
		{"admin cannot delete", RoleAdmin, false, ErrNotAllowed},
		{"member cannot delete", RoleMember, false, ErrNotAllowed},
		{"permission is checked before the personal rule", RoleAdmin, true, ErrNotAllowed},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := CanDelete(test.actor, test.personal); !errors.Is(got, test.want) {
				t.Fatalf("got %v, want %v", got, test.want)
			}
		})
	}
}

func TestRuleMessagesAreVerbatim(t *testing.T) {
	for err, want := range map[error]string{
		ErrInvalidRole:          "Select a valid role.",
		ErrLastOwner:            "An organization must keep at least one owner.",
		ErrPersonalOwnerRole:    "The personal owner's role cannot change.",
		ErrPersonalOwnerRemoval: "The personal owner cannot be removed.",
		ErrPersonalLeave:        "You cannot leave your personal organization.",
		ErrPersonalDelete:       "A personal organization cannot be deleted.",
	} {
		if err.Error() != want {
			t.Errorf("message = %q, want %q", err.Error(), want)
		}
	}
}
