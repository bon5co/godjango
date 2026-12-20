package orgs

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/bon5co/godjango/project"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type appConfig struct{}

func (appConfig) Name() string { return "orgs" }

// MigrationFS returns the app's migrations: one pair per dialect creating
// orgs_organizations, orgs_memberships and orgs_invitations.
func (appConfig) MigrationFS() fs.FS {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}

// RolesProvider is implemented by the project's settings type. It is how the
// project declares application permissions per role (see RolePermissions).
type RolesProvider interface {
	OrganizationRoles() RolePermissions
}

// SettingsChecks makes project.Check (and so godjango check and server start)
// fail when the project's declared roles are invalid, or when the project
// registers the orgs app without declaring any.
func (appConfig) SettingsChecks(settings project.Settings) []project.Check {
	return []project.Check{{
		Name: "roles",
		Run: func(context.Context) error {
			provider, ok := settings.(RolesProvider)
			if !ok {
				return errors.New(
					"project settings must provide OrganizationRoles() orgs.RolePermissions",
				)
			}
			if err := ValidateRoles(provider.OrganizationRoles()); err != nil {
				return fmt.Errorf("invalid OrganizationRoles(): %w", err)
			}
			return nil
		},
	}}
}

// App is the project app value; list it after auth.App in the project's app
// registry.
var App appConfig
