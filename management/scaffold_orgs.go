package management

import (
	"os"
	"path/filepath"
	"strings"
)

// orgsMarkerKey is the .godjango marker line that records a project has
// organizations.
const orgsMarkerKey = "orgs"

func orgsMarkerLine(enabled bool) string {
	if !enabled {
		return ""
	}
	return orgsMarkerKey + "=true\n"
}

// projectUsesOrgs reads the project marker. The marker is key=value lines;
// anything else in it (older projects, free text) is ignored, and a missing or
// unreadable marker means no organizations.
func projectUsesOrgs(root string) bool {
	content, err := os.ReadFile(filepath.Join(root, ProjectMarker))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(content), "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if found && strings.TrimSpace(key) == orgsMarkerKey && strings.TrimSpace(value) == "true" {
			return true
		}
	}
	return false
}

// applyOrgsTemplate fills the organization placeholders of a generated file:
// with the organization wiring when the project has organizations, and without
// a trace of the feature otherwise. A placeholder alone on its line takes the
// line's newline with it.
func applyOrgsTemplate(content string, enabled bool) string {
	for _, placeholder := range orgsPlaceholders {
		replacement := placeholder.without
		if enabled {
			replacement = placeholder.with
		}
		content = strings.ReplaceAll(content, placeholder.name+"\n", replacement)
		content = strings.ReplaceAll(content, placeholder.name, replacement)
	}
	return content
}

// orgsPlaceholder is one place where the generated files differ. A replacement
// ends in a newline, or is empty.
type orgsPlaceholder struct {
	name, with, without string
}

var orgsPlaceholders = []orgsPlaceholder{
	{name: "ORGS_IMPORT", with: "\t\"github.com/bon5co/godjango/orgs\"\n"},
	{name: "ORGS_APP", with: "\t\torgs.App,\n"},
	{name: "ORGS_COMMANDS_SERVICES", with: "\tservices := Services()\n"},
	{name: "ORGS_COMMANDS", with: "\tregistered = append(registered, orgs.Commands(services)...)\n"},
	{
		name:    "ORGS_SITE_STD_IMPORT",
		with:    "\t\"log/slog\"\n",
		without: "\t\"net/http\"\n",
	},
	{
		name: "ORGS_AUTH_STORE_OPTIONS",
		with: `	// Every new account gets a personal organization.
	return []auth.StoreOption{auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())}
`,
		without: "\treturn nil\n",
	},
	{name: "ORGS_ROUTES", with: generatedOrgsRoutes, without: generatedHomeRoutes},
	{
		name: "ORGS_SETTINGS_FUNCS",
		with: `
// OrganizationRoles declares the permissions this application grants to each
// organization role, on top of the built-in organization permissions.
//
// Roles are cumulative: an admin has every member permission and an owner has
// every admin permission, so list a permission once, at the lowest role that
// should have it. Entries are auth.Permission values in "app.codename" form,
// and the "orgs." app label is reserved. A bad entry fails godjango check and
// keeps the server from starting. For example:
//
//	return orgs.RolePermissions{
//		Member: []auth.Permission{"books.view_book"},
//		Admin:  []auth.Permission{"books.change_book"},
//		Owner:  []auth.Permission{"books.delete_book"},
//	}
func OrganizationRoles() orgs.RolePermissions {
	return orgs.RolePermissions{}
}

// OrganizationRoles lets the orgs app read the declaration above when it
// checks the project.
func (Settings) OrganizationRoles() orgs.RolePermissions {
	return OrganizationRoles()
}
`,
	},
}
