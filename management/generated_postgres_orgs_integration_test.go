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

// The generated project with organizations on a real PostgreSQL schema: the
// orgs migration applies, a superuser created by the CLI gets a personal
// organization in the same transaction, the CLI leaves no connection open, and
// the generated server serves the organization pages.
func TestGeneratedOrganizationsProjectOnRealPostgres(t *testing.T) {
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
	schema := fmt.Sprintf("godjango_orgs_%d", time.Now().UnixNano())
	quotedSchema := "\"" + schema + "\""
	if _, err := admin.Bun().ExecContext(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Bun().ExecContext(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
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
	if err := admin.Bun().NewRaw("SELECT o.slug, m.role"+
		" FROM "+quotedSchema+".auth_users u"+
		" JOIN "+quotedSchema+".orgs_organizations o ON o.personal_user_id = u.id"+
		" JOIN "+quotedSchema+".orgs_memberships m ON m.organization_id = o.id AND m.user_id = u.id"+
		" WHERE u.username = 'root'").Scan(ctx, &personal); err != nil {
		t.Fatal(err)
	}
	if len(personal) != 1 || personal[0].Slug != "root" || personal[0].Role != "owner" {
		t.Fatalf("personal organization = %+v, want root/owner", personal)
	}

	var active int
	if err := admin.Bun().NewRaw(
		"SELECT count(*) FROM pg_stat_activity WHERE application_name = ?", applicationName,
	).Scan(ctx, &active); err != nil {
		t.Fatal(err)
	}
	if active != 0 {
		t.Fatalf("management commands left %d database connections open", active)
	}

	exerciseGeneratedOrgsServer(t, root, []string{"DATABASE_URL=" + parsed.String()})
}
