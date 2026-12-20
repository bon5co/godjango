package orgs

import (
	"sort"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
)

func permissionNames(set map[auth.Permission]struct{}) []string {
	names := make([]string, 0, len(set))
	for permission := range set {
		names = append(names, string(permission))
	}
	sort.Strings(names)
	return names
}

func TestBuiltInPermissionTable(t *testing.T) {
	// The role permission table in docs/organizations.md, row by row. A blank cell is false.
	// RULING(Handler 2026-12-20): roles are fixed (owner, admin, member), each with a permission set.
	table := []struct {
		permission auth.Permission
		member     bool
		admin      bool
		owner      bool
	}{
		{"orgs.view_organization", true, true, true},
		{"orgs.view_member", true, true, true},
		{"orgs.change_organization", false, true, true},
		{"orgs.invite_member", false, true, true},
		{"orgs.remove_member", false, true, true},
		{"orgs.change_member_role", false, false, true},
		{"orgs.delete_organization", false, false, true},
	}
	for _, row := range table {
		for role, want := range map[Role]bool{RoleMember: row.member, RoleAdmin: row.admin, RoleOwner: row.owner} {
			if got := Allowed(role, row.permission, RolePermissions{}); got != want {
				t.Errorf("Allowed(%s, %s) = %v, want %v", role, row.permission, got, want)
			}
		}
	}
	if len(table) != len(permissionNames(Permissions(RoleOwner, RolePermissions{}))) {
		t.Errorf("owner holds %v; the spec table has %d permissions", permissionNames(Permissions(RoleOwner, RolePermissions{})), len(table))
	}
}

func TestConstantsMatchTheDocumentedNames(t *testing.T) {
	for constant, want := range map[auth.Permission]string{
		ViewOrganization:   "orgs.view_organization",
		ViewMember:         "orgs.view_member",
		ChangeOrganization: "orgs.change_organization",
		InviteMember:       "orgs.invite_member",
		RemoveMember:       "orgs.remove_member",
		ChangeMemberRole:   "orgs.change_member_role",
		DeleteOrganization: "orgs.delete_organization",
	} {
		if string(constant) != want {
			t.Errorf("constant = %q, want %q", constant, want)
		}
	}
}

func TestProjectPermissionsAreCumulative(t *testing.T) {
	configured := RolePermissions{
		Member: []auth.Permission{"books.view_book"},
		Admin:  []auth.Permission{"books.change_book"},
		Owner:  []auth.Permission{"books.delete_book"},
	}
	for _, test := range []struct {
		role       Role
		permission auth.Permission
		want       bool
	}{
		{RoleMember, "books.view_book", true},
		{RoleMember, "books.change_book", false},
		{RoleMember, "books.delete_book", false},
		{RoleAdmin, "books.view_book", true},
		{RoleAdmin, "books.change_book", true},
		{RoleAdmin, "books.delete_book", false},
		{RoleOwner, "books.view_book", true},
		{RoleOwner, "books.change_book", true},
		{RoleOwner, "books.delete_book", true},
		{RoleOwner, "books.unknown", false},
		// Built-ins stay put when a project declares its own.
		{RoleMember, ChangeOrganization, false},
		{RoleAdmin, ChangeOrganization, true},
	} {
		if got := Allowed(test.role, test.permission, configured); got != test.want {
			t.Errorf("Allowed(%s, %s) = %v, want %v", test.role, test.permission, got, test.want)
		}
	}
}

func TestAllowedRefusesUnknownRolesAndEmptyPermissions(t *testing.T) {
	for _, role := range []Role{"", "superuser", "Owner", "viewer"} {
		for _, permission := range []auth.Permission{ViewOrganization, "", "books.view_book"} {
			configured := RolePermissions{Member: []auth.Permission{"books.view_book"}}
			if Allowed(role, permission, configured) {
				t.Errorf("Allowed(%q, %q) = true", role, permission)
			}
		}
	}
	if Allowed(RoleOwner, "", RolePermissions{}) {
		t.Error("an empty permission is allowed")
	}
}

func TestRoleParsingAndOrder(t *testing.T) {
	for _, value := range []string{"owner", "admin", "member"} {
		if role, ok := ParseRole(value); !ok || string(role) != value || !role.Valid() {
			t.Errorf("ParseRole(%q) = %q, %v", value, role, ok)
		}
	}
	for _, value := range []string{"", "Owner", "ADMIN", "guest", " member", "member "} {
		if role, ok := ParseRole(value); ok || role.Valid() {
			t.Errorf("ParseRole(%q) = %q, %v; want invalid", value, role, ok)
		}
	}
	if !(RoleOwner.Rank() < RoleAdmin.Rank() && RoleAdmin.Rank() < RoleMember.Rank() && RoleMember.Rank() < Role("x").Rank()) {
		t.Error("ranks are not ordered owner < admin < member < unknown")
	}
	if got := Roles(); len(got) != 3 || got[0] != RoleOwner || got[1] != RoleAdmin || got[2] != RoleMember {
		t.Errorf("Roles() = %v", got)
	}
}

func TestValidateRoles(t *testing.T) {
	if err := ValidateRoles(RolePermissions{}); err != nil {
		t.Fatalf("empty roles: %v", err)
	}
	if err := ValidateRoles(RolePermissions{
		Member: []auth.Permission{"books.view_book"},
		Admin:  []auth.Permission{"books.change_book", "reports.view"},
		Owner:  []auth.Permission{"books.delete_book"},
	}); err != nil {
		t.Fatalf("valid roles: %v", err)
	}
	for _, test := range []struct {
		name       string
		roles      RolePermissions
		wantInText []string
	}{
		{"no dot", RolePermissions{Member: []auth.Permission{"viewbook"}}, []string{"member", `"viewbook"`, "app.codename"}},
		{"two dots", RolePermissions{Admin: []auth.Permission{"a.b.c"}}, []string{"admin", `"a.b.c"`, "app.codename"}},
		{"empty app", RolePermissions{Owner: []auth.Permission{".view"}}, []string{"owner", `".view"`}},
		{"empty codename", RolePermissions{Member: []auth.Permission{"books."}}, []string{`"books."`}},
		{"empty entry", RolePermissions{Member: []auth.Permission{""}}, []string{`""`}},
		{"reserved label", RolePermissions{Admin: []auth.Permission{"orgs.export_members"}}, []string{"admin", `"orgs.export_members"`, "reserved"}},
		{"reserved label even for a built-in name", RolePermissions{Member: []auth.Permission{ViewOrganization}}, []string{"reserved", "orgs.view_organization"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateRoles(test.roles)
			if err == nil {
				t.Fatal("ValidateRoles accepted a bad entry")
			}
			for _, fragment := range test.wantInText {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("error %q does not contain %q", err, fragment)
				}
			}
		})
	}
	err := ValidateRoles(RolePermissions{
		Member: []auth.Permission{"bad"},
		Owner:  []auth.Permission{"orgs.x", "good.one"},
	})
	if err == nil || !strings.Contains(err.Error(), `"bad"`) || !strings.Contains(err.Error(), `"orgs.x"`) {
		t.Fatalf("every bad entry should be named, got %v", err)
	}
	if strings.Contains(err.Error(), "good.one") {
		t.Fatalf("a valid entry is named as bad: %v", err)
	}
}

func TestPermissionValid(t *testing.T) {
	for permission, want := range map[auth.Permission]bool{
		"books.view": true, "a.b": true, "": false, ".": false, "a.": false, ".b": false, "a.b.c": false, "ab": false,
	} {
		if got := permission.Valid(); got != want {
			t.Errorf("Permission(%q).Valid() = %v, want %v", permission, got, want)
		}
	}
}
