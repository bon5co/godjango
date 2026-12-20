//go:build integration

package management

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
)

// postgresSchema is a throwaway schema on the integration database, with
// DATABASE_URL pointed at it for the test.
type postgresSchema struct {
	admin           *database.DB
	quoted          string
	dsn             string
	applicationName string
}

func newPostgresSchema(t *testing.T) postgresSchema {
	t.Helper()
	baseDSN := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	ctx := context.Background()
	admin, err := database.Open(ctx, database.DefaultConfig(baseDSN))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := fmt.Sprintf("godjango_gen_%d", time.Now().UnixNano())
	quoted := "\"" + schema + "\""
	if _, err := admin.Bun().ExecContext(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Bun().ExecContext(context.Background(), "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	applicationName := schema + "_manager"
	query.Set("application_name", applicationName)
	parsed.RawQuery = query.Encode()
	t.Setenv("DATABASE_URL", parsed.String())
	return postgresSchema{admin: admin, quoted: quoted, dsn: parsed.String(), applicationName: applicationName}
}

func (schema postgresSchema) openConnections(t *testing.T) int {
	t.Helper()
	var active int
	if err := schema.admin.Bun().NewRaw(
		"SELECT count(*) FROM pg_stat_activity WHERE application_name = ?", schema.applicationName,
	).Scan(context.Background(), &active); err != nil {
		t.Fatal(err)
	}
	return active
}

// The generated project without organizations on a real PostgreSQL schema:
// the fourth cell of the project matrix. It checks, migrates without the orgs
// app, creates no organization tables, and creates a user with no organization.
func TestGeneratedProjectWithoutOrganizationsOnRealPostgres(t *testing.T) {
	schema := newPostgresSchema(t)
	ctx := context.Background()
	root := generateShape(t, projectShape{"postgres", false})
	if got := runGeneratedCommand(t, root, []string{"check"}, ""); !strings.Contains(got, "no issues") {
		t.Fatalf("check output: %s", got)
	}
	migrated := runGeneratedCommand(t, root, []string{"migrate"}, "")
	if !strings.Contains(migrated, "auth") || strings.Contains(migrated, "orgs") {
		t.Fatalf("migrate output %q, want auth and no orgs", migrated)
	}
	if status := runGeneratedCommand(t, root, []string{"migrationstatus"}, ""); strings.Contains(status, "orgs") {
		t.Fatalf("migration status mentions orgs: %q", status)
	}
	runGeneratedCommand(t, root, []string{
		"createsuperuser", "--username", "root", "--email", "root@example.com", "--password-stdin",
	}, "root-password\n")

	for _, table := range []string{"orgs_organizations", "orgs_memberships", "orgs_invitations"} {
		var found *string
		if err := schema.admin.Bun().NewRaw("SELECT to_regclass(?)", strings.Trim(schema.quoted, `"`)+"."+table).Scan(ctx, &found); err != nil {
			t.Fatal(err)
		}
		if found != nil {
			t.Errorf("table %s exists in a project without organizations", table)
		}
	}
	var users int
	if err := schema.admin.Bun().NewRaw("SELECT count(*) FROM "+schema.quoted+".auth_users").Scan(ctx, &users); err != nil || users != 1 {
		t.Fatalf("users = %d, %v", users, err)
	}
	if active := schema.openConnections(t); active != 0 {
		t.Fatalf("management commands left %d database connections open", active)
	}
}

// The generated project with organizations on a real PostgreSQL schema: the
// orgs migration applies, a superuser created by the CLI gets a personal
// organization in the same transaction, the CLI leaves no connection open, and
// the generated server serves the organization pages.
func TestGeneratedOrganizationsProjectOnRealPostgres(t *testing.T) {
	schema := newPostgresSchema(t)
	ctx := context.Background()
	root := generateShape(t, projectShape{"postgres", true})
	if got := runGeneratedCommand(t, root, []string{"check"}, ""); !strings.Contains(got, "no issues") {
		t.Fatalf("check output: %s", got)
	}
	migrated := runGeneratedCommand(t, root, []string{"migrate"}, "")
	for _, fragment := range []string{"auth", "orgs"} {
		if !strings.Contains(migrated, fragment) {
			t.Fatalf("migrate output %q does not contain %q", migrated, fragment)
		}
	}
	if status := runGeneratedCommand(t, root, []string{"migrationstatus"}, ""); !strings.Contains(status, "[X] 20261220120000_orgs") {
		t.Fatalf("migration status = %q", status)
	}
	runGeneratedCommand(t, root, []string{
		"createsuperuser", "--username", "root", "--email", "root@example.com", "--password-stdin",
	}, "root-password\n")

	var personal []struct {
		Slug string `bun:"slug"`
		Role string `bun:"role"`
	}
	if err := schema.admin.Bun().NewRaw("SELECT o.slug, m.role"+
		" FROM "+schema.quoted+".auth_users u"+
		" JOIN "+schema.quoted+".orgs_organizations o ON o.personal_user_id = u.id"+
		" JOIN "+schema.quoted+".orgs_memberships m ON m.organization_id = o.id AND m.user_id = u.id"+
		" WHERE u.username = 'root'").Scan(ctx, &personal); err != nil {
		t.Fatal(err)
	}
	if len(personal) != 1 || personal[0].Slug != "root" || personal[0].Role != "owner" {
		t.Fatalf("personal organization = %+v, want root/owner", personal)
	}
	if active := schema.openConnections(t); active != 0 {
		t.Fatalf("management commands left %d database connections open", active)
	}

	exerciseGeneratedOrgsServer(t, root, []string{"DATABASE_URL=" + schema.dsn})
}
