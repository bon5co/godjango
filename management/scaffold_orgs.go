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
// with the organization wiring when the project has organizations, with
// nothing otherwise, so a project without them carries no trace of the feature.
// A placeholder alone on its line takes the line's newline with it.
func applyOrgsTemplate(content string, enabled bool) string {
	for placeholder, replacement := range orgsPlaceholders {
		if !enabled {
			replacement = ""
		}
		content = strings.ReplaceAll(content, placeholder+"\n", replacement)
		content = strings.ReplaceAll(content, placeholder, replacement)
	}
	return content
}

var orgsPlaceholders = map[string]string{
	"AUTH_STORE_OPTIONS": ", auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())",

	"ORGS_SERVER_STD_IMPORTS": "\t\"log/slog\"\n",
	"ORGS_SERVER_IMPORT":      "\t\"github.com/bon5co/godjango/orgs\"\n",
	"ORGS_SERVER_CHECK": `	// The roles declared in settings.go are validated before anything listens:
	// a bad entry stops the server here, naming the entry.
	if err := configured.Check(context.Background()); err != nil {
		exit(err)
	}
`,
	"ORGS_SERVER_ROUTES": `	// Organizations: the root redirect, /orgs/, /o/{slug}/ and the invitation
	// pages. SendInvitation sits next to SendReset above and is the one place
	// to plug in real delivery; until then the accept link is only logged, so
	// invitations work locally without mail.
	orgHandlers, err := orgs.NewHandlers(orgs.Config{
		Store: orgs.NewStore(db),
		Roles: configuredproject.OrganizationRoles(),
		SendInvitation: func(ctx context.Context, message orgs.InvitationMessage) error {
			slog.InfoContext(
				ctx,
				"invitation created",
				"organization", message.Organization.Slug,
				"email", message.Email,
				"url", message.URL,
			)
			return nil
		},
	})
	if err != nil {
		exit(err)
	}
	orgHandlers.Routes(router, configured, routerConfig.Services)
`,

	"ORGS_SETTINGS_IMPORT": "\t\"github.com/bon5co/godjango/orgs\"\n",
	"ORGS_SETTINGS_FUNCS": `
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

	"ORGS_SERVICES_IMPORT": "\t\"github.com/bon5co/godjango/orgs\"\n",
}
