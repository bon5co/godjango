package management

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
)

// The four project shapes startproject generates: PostgreSQL or SQLite, with
// or without organizations (S28-S31). Each must build, vet, test, migrate and
// check, and a project without organizations must carry no trace of them.

type projectShape struct {
	database string
	orgs     bool
}

func (shape projectShape) name() string {
	name := shape.database
	if shape.orgs {
		name += "+orgs"
	}
	return name
}

var allProjectShapes = []projectShape{
	{"postgres", false}, {"postgres", true}, {"sqlite", false}, {"sqlite", true},
}

func generateShape(t *testing.T, shape projectShape) string {
	t.Helper()
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	root, err := (Scaffolder{
		FrameworkVersion: "v0.0.0",
		FrameworkReplace: frameworkRoot,
		Database:         shape.database,
		Orgs:             shape.orgs,
	}).StartProject(context.Background(), t.TempDir(), "bookshelf")
	if err != nil {
		t.Fatalf("StartProject(%s): %v", shape.name(), err)
	}
	return root
}

func readGenerated(t *testing.T, root, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// RULING(Handler 2026-12-20): godjango startproject chooses whether a project has organizations.
func TestStartProjectGeneratesEveryShapeWithOrWithoutOrganizations(t *testing.T) {
	for _, shape := range allProjectShapes {
		t.Run(shape.name(), func(t *testing.T) {
			t.Parallel()
			root := generateShape(t, shape)
			marker := readGenerated(t, root, ProjectMarker)
			apps := readGenerated(t, root, "internal/project/apps.go")
			settings := readGenerated(t, root, "internal/project/settings.go")
			server := readGenerated(t, root, "cmd/server/main.go")
			site := readGenerated(t, root, "internal/project/site.go")
			services := readGenerated(t, root, "internal/project/services.go")

			if shape.orgs {
				if !strings.Contains(marker, "orgs=true\n") {
					t.Errorf("marker %q has no orgs=true line", marker)
				}
				authIndex := strings.Index(apps, "auth.App,")
				orgsIndex := strings.Index(apps, "orgs.App,")
				if authIndex < 0 || orgsIndex < authIndex {
					t.Errorf("apps.go must list auth.App, then orgs.App:\n%s", apps)
				}
				if !strings.Contains(apps, `"github.com/bon5co/godjango/orgs"`) {
					t.Errorf("apps.go does not import orgs:\n%s", apps)
				}
				for _, fragment := range []string{
					"func OrganizationRoles() orgs.RolePermissions",
					"return orgs.RolePermissions{}",
					"cumulative",
				} {
					if !strings.Contains(settings, fragment) {
						t.Errorf("settings.go missing %q", fragment)
					}
				}
				for _, fragment := range []string{
					"auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())",
					"orgs.NewHandlers(orgs.Config{",
					".Routes(router, configured, services)",
					`slog.InfoContext(`,
					`"invitation created"`,
				} {
					if !strings.Contains(site, fragment) {
						t.Errorf("site.go missing %q", fragment)
					}
				}
				if strings.Index(site, "SendInvitation:") < strings.Index(site, "SendReset:") ||
					!strings.Contains(site, "SendReset:") {
					t.Error("SendInvitation does not sit after SendReset in site.go")
				}
				// The server and the management commands build their auth store with
				// the same options, declared once.
				if got := strings.Count(server+site+services, "orgs.PersonalOrganizationHook()"); got != 1 {
					t.Errorf("the personal organization hook is named %d times, want 1", got)
				}
			} else {
				if strings.Contains(marker, "orgs") {
					t.Errorf("marker %q mentions orgs", marker)
				}
				for name, content := range map[string]string{
					"apps.go": apps, "settings.go": settings, "cmd/server/main.go": server, "services.go": services, "site.go": site,
				} {
					if strings.Contains(content, "orgs") || strings.Contains(content, "ORGS_") ||
						strings.Contains(content, "AUTH_STORE_OPTIONS") || strings.Contains(content, "invitation") {
						t.Errorf("%s of a project without organizations mentions them:\n%s", name, content)
					}
				}
				if strings.Contains(apps, "orgs.App") {
					t.Error("apps.go lists orgs.App")
				}
			}
			// How the server starts is the framework's.
			if !strings.Contains(server, "os.Exit(web.Main(configuredproject.Site))") {
				t.Errorf("cmd/server/main.go does not hand the project to web.Main:\n%s", server)
			}
			// The imports stay in two groups: standard library, then the rest.
			if !strings.Contains(server, "\t\"os\"\n\n\t") {
				t.Errorf("cmd/server/main.go lost the blank line after the standard-library imports:\n%s", server)
			}
			// Nobody has to look for the switch that closes sign-up.
			if !strings.Contains(site, "DisableSignup: false,") {
				t.Errorf("site.go does not show DisableSignup:\n%s", site)
			}
			if strings.Contains(server+site, "auth.NewBunStore(") ||
				!strings.Contains(services, "auth.NewBunStore(db, AuthStoreOptions()...)") {
				t.Error("an auth store is built somewhere other than openAuth, or without the project's options")
			}
			// Both shapes register the auth app.
			if !strings.Contains(apps, "auth.App,") {
				t.Errorf("apps.go does not list auth.App:\n%s", apps)
			}
			if !regexp.MustCompile(`Auth:\s+openAuth,`).MatchString(services) {
				t.Error("services.go does not offer the auth manager to app commands")
			}
			runGo(t, root, "build", "./...")
			runGo(t, root, "vet", "./...")
			runGo(t, root, "test", "./...")
		})
	}
}

func TestStartAppKeepsOrganizationsOnlyWhereTheMarkerSaysSo(t *testing.T) {
	for _, withOrgs := range []bool{false, true} {
		t.Run(fmt.Sprintf("orgs=%v", withOrgs), func(t *testing.T) {
			t.Parallel()
			root := generateShape(t, projectShape{"sqlite", withOrgs})
			// The generated cmd/manage passes a zero Scaffolder; so does this.
			if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
				t.Fatal(err)
			}
			if err := (Scaffolder{}).StartApp(root, "accounts"); err != nil {
				t.Fatal(err)
			}
			apps := readGenerated(t, root, "internal/project/apps.go")
			authIndex := strings.Index(apps, "auth.App,")
			orgsIndex := strings.Index(apps, "orgs.App,")
			accountsIndex := strings.Index(apps, "accounts.New(),")
			libraryIndex := strings.Index(apps, "library.New(),")
			if authIndex < 0 || accountsIndex < 0 || libraryIndex < accountsIndex {
				t.Fatalf("apps.go order:\n%s", apps)
			}
			if withOrgs {
				if orgsIndex < authIndex || orgsIndex > accountsIndex {
					t.Errorf("apps.go must keep auth.App, orgs.App, then the project apps:\n%s", apps)
				}
				if !strings.Contains(apps, `"github.com/bon5co/godjango/orgs"`) {
					t.Errorf("orgs import lost:\n%s", apps)
				}
			} else if orgsIndex >= 0 || strings.Contains(apps, "godjango/orgs") {
				t.Errorf("startapp added orgs to a project without it:\n%s", apps)
			}
			// The marker is untouched.
			if got := strings.Contains(readGenerated(t, root, ProjectMarker), "orgs=true"); got != withOrgs {
				t.Errorf("marker has orgs=true: %v, want %v", got, withOrgs)
			}
			runGo(t, root, "vet", "./...")
			runGo(t, root, "build", "./...")
		})
	}
}

func TestProjectMarkerParsingToleratesFreeText(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    bool
	}{
		{"written by startproject --orgs", "module=x\nframework=y\norgs=true\n", true},
		{"windows line endings", "module=x\r\norgs=true\r\n", true},
		{"padding around the line", "module=x\n  orgs = true  \n", true},
		{"without organizations", "module=x\nframework=y\n", false},
		{"explicitly false", "module=x\norgs=false\n", false},
		{"free text, as older projects and fixtures write it", "generated by GoDjangGo\n", false},
		{"the word orgs inside another value", "module=orgs\nframework=orgs=true-ish\n", false},
		{"empty", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, ProjectMarker), []byte(test.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := projectUsesOrgs(root); got != test.want {
				t.Fatalf("projectUsesOrgs = %v, want %v", got, test.want)
			}
		})
	}
	if projectUsesOrgs(t.TempDir()) {
		t.Fatal("a directory with no marker reports organizations")
	}
}

func TestStartProjectCommandAcceptsOrgsAndDatabaseFlagsInAnyOrder(t *testing.T) {
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"startproject", "--orgs", "--db", "sqlite", "bookshelf"},
		{"startproject", "--db", "sqlite", "--orgs", "bookshelf"},
		{"startproject", "bookshelf", "--orgs", "--db", "sqlite"},
		{"startproject", "--db", "sqlite", "bookshelf", "--orgs"},
	} {
		t.Run(strings.Join(args[1:], " "), func(t *testing.T) {
			t.Parallel()
			parent := t.TempDir()
			var output bytes.Buffer
			code := ExecuteGlobal(context.Background(), args, GlobalOptions{
				Version: "v0.0.0", WorkingDirectory: parent, FrameworkReplace: frameworkRoot,
			}, Streams{Out: &output, Err: &output})
			if code != ExitOK {
				t.Fatalf("exit %d: %s", code, output.String())
			}
			root := filepath.Join(parent, "bookshelf")
			if !strings.Contains(readGenerated(t, root, ProjectMarker), "orgs=true") {
				t.Error("marker has no orgs=true")
			}
			if !strings.Contains(readGenerated(t, root, "internal/project/settings.go"), "sqlite:./db.sqlite") {
				t.Error("--db sqlite was not honoured")
			}
			if !strings.Contains(readGenerated(t, root, "internal/project/apps.go"), "orgs.App,") {
				t.Error("apps.go has no orgs.App")
			}
		})
	}

	t.Run("without --orgs the project has none", func(t *testing.T) {
		t.Parallel()
		parent := t.TempDir()
		var output bytes.Buffer
		code := ExecuteGlobal(context.Background(), []string{"startproject", "--db", "sqlite", "bookshelf"}, GlobalOptions{
			Version: "v0.0.0", WorkingDirectory: parent, FrameworkReplace: frameworkRoot,
		}, Streams{Out: &output, Err: &output})
		if code != ExitOK {
			t.Fatalf("exit %d: %s", code, output.String())
		}
		if strings.Contains(readGenerated(t, filepath.Join(parent, "bookshelf"), ProjectMarker), "orgs") {
			t.Error("marker mentions orgs")
		}
	})
}

func TestStartProjectCommandRefusesBadArgumentsWithUsage(t *testing.T) {
	for _, args := range [][]string{
		{"startproject"},
		{"startproject", "--orgs"},
		{"startproject", "--db"},
		{"startproject", "--db", "mysql", "bookshelf"},
		{"startproject", "one", "two"},
		{"startproject", "--orgs", "--db", "sqlite"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			parent := t.TempDir()
			var output bytes.Buffer
			code := ExecuteGlobal(context.Background(), args, GlobalOptions{
				Version: "v0.0.0", WorkingDirectory: parent,
			}, Streams{Out: &output, Err: &output})
			if code != ExitUsage {
				t.Fatalf("exit %d, want %d: %s", code, ExitUsage, output.String())
			}
			if !strings.Contains(output.String(), "usage: godjango startproject [--db postgres|sqlite] [--orgs] <name>") {
				t.Fatalf("usage text = %q", output.String())
			}
			if entries, _ := os.ReadDir(parent); len(entries) != 0 {
				t.Fatalf("a refused startproject created %v", entries)
			}
		})
	}
	var help bytes.Buffer
	if code := ExecuteGlobal(context.Background(), []string{"--help"}, GlobalOptions{}, Streams{Out: &help, Err: &help}); code != ExitOK {
		t.Fatalf("help exit %d", code)
	}
	for _, fragment := range []string{"[--orgs]", "--orgs  "} {
		if !strings.Contains(help.String(), fragment) {
			t.Errorf("help does not document %q:\n%s", fragment, help.String())
		}
	}
}

// manage runs a project command through the project's own cmd/manage.
func manage(t *testing.T, root string, stdin string, env []string, args ...string) string {
	t.Helper()
	command := exec.Command("go", append([]string{"run", "./cmd/manage"}, args...)...)
	command.Dir = root
	command.Env = append(withoutEnv(os.Environ(), "DATABASE_URL"), env...)
	command.Stdin = strings.NewReader(stdin)
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		t.Fatalf("manage %s: %v\n%s", strings.Join(args, " "), err, output.String())
	}
	return output.String()
}

func withoutEnv(environment []string, names ...string) []string {
	var kept []string
	for _, item := range environment {
		drop := false
		for _, name := range names {
			if strings.HasPrefix(item, name+"=") {
				drop = true
			}
		}
		if !drop {
			kept = append(kept, item)
		}
	}
	return kept
}

func sqliteTables(t *testing.T, root string) map[string]bool {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(root, "db.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var names []string
	if err := db.Bun().NewRaw("SELECT name FROM sqlite_master WHERE type = 'table'").Scan(ctx, &names); err != nil {
		t.Fatal(err)
	}
	tables := make(map[string]bool, len(names))
	for _, name := range names {
		tables[name] = true
	}
	return tables
}

func TestGeneratedSQLiteProjectsMigrateAndCheckWithAndWithoutOrganizations(t *testing.T) {
	for _, withOrgs := range []bool{false, true} {
		t.Run(fmt.Sprintf("orgs=%v", withOrgs), func(t *testing.T) {
			t.Parallel()
			root := generateShape(t, projectShape{"sqlite", withOrgs})
			if got := manage(t, root, "", nil, "check"); !strings.Contains(got, "System check identified no issues.") {
				t.Fatalf("check output: %s", got)
			}
			migrated := manage(t, root, "", nil, "migrate")
			if !strings.Contains(migrated, "Applied 20260731130000_auth") {
				t.Fatalf("migrate output: %s", migrated)
			}
			if got := strings.Contains(migrated, "Applied 20261220120000_orgs"); got != withOrgs {
				t.Fatalf("migrate applied orgs = %v, want %v:\n%s", got, withOrgs, migrated)
			}
			status := manage(t, root, "", nil, "migrationstatus")
			if got := strings.Contains(status, "[X] 20261220120000_orgs"); got != withOrgs {
				t.Fatalf("migrationstatus lists orgs = %v, want %v:\n%s", got, withOrgs, status)
			}
			tables := sqliteTables(t, root)
			for _, table := range []string{"orgs_organizations", "orgs_memberships", "orgs_invitations"} {
				if tables[table] != withOrgs {
					t.Errorf("table %s exists = %v, want %v", table, tables[table], withOrgs)
				}
			}
			if !tables["auth_users"] {
				t.Error("auth_users is missing")
			}
		})
	}
}

func TestGeneratedOrgsCommandsCreateExactlyOnePersonalOrganizationPerUser(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", true})
	manage(t, root, "", nil, "migrate")
	manage(t, root, "first-secret\n", nil, "createsuperuser", "--username", "Root", "--email", "root@example.com", "--password-stdin")
	manage(t, root, "second-secret\n", nil, "changepassword", "Root", "--password-stdin")

	// An app command builds its users through ProjectServices.Auth.
	if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
		t.Fatal(err)
	}
	command := `package library

import (
	"context"
	"fmt"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/management"
)

func Commands(services management.ProjectServices) []management.Command {
	return []management.Command{{
		Name:    "adduser",
		Summary: "Create a user through the project's auth manager",
		Run: func(ctx context.Context, args []string, streams management.Streams) error {
			manager, closeAuth, err := services.Auth(ctx)
			if err != nil {
				return err
			}
			defer closeAuth()
			user, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: args[0]})
			if err != nil {
				return err
			}
			fmt.Fprintf(streams.Out, "created %s\n", user.Username)
			return nil
		},
	}}
}
`
	if err := os.WriteFile(filepath.Join(root, "apps", "library", "commands.go"), []byte(command), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := manage(t, root, "", nil, "adduser", "Alice Smith"); !strings.Contains(got, "created Alice Smith") {
		t.Fatalf("adduser output: %s", got)
	}

	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(root, "db.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	type row struct {
		Username string  `bun:"username"`
		Name     string  `bun:"name"`
		Slug     string  `bun:"slug"`
		Personal *string `bun:"personal_user_id"`
		Role     string  `bun:"role"`
		UserID   string  `bun:"user_id"`
	}
	var rows []row
	if err := db.Bun().NewRaw(`SELECT u.username, o.name, o.slug, o.personal_user_id, m.role, u.id AS user_id
		FROM auth_users u
		JOIN orgs_organizations o ON o.personal_user_id = u.id
		JOIN orgs_memberships m ON m.organization_id = o.id AND m.user_id = u.id
		ORDER BY u.username`).Scan(ctx, &rows); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"Alice Smith": {"alice-smith", "owner"}, "Root": {"root", "owner"}}
	if len(rows) != len(want) {
		t.Fatalf("personal organizations = %+v, want one per user (%d)", rows, len(want))
	}
	for _, found := range rows {
		expected, ok := want[found.Username]
		if !ok || found.Name != found.Username || found.Slug != expected[0] || found.Role != expected[1] ||
			found.Personal == nil || *found.Personal != found.UserID {
			t.Errorf("row %+v, want slug %q role %q", found, expected[0], expected[1])
		}
	}
	var total int
	if err := db.Bun().NewRaw("SELECT count(*) FROM orgs_organizations").Scan(ctx, &total); err != nil || total != 2 {
		t.Fatalf("organizations = %d, %v; changepassword must not create one", total, err)
	}
}

func TestGeneratedCheckAndServerRefuseInvalidOrganizationRoles(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", true})
	manage(t, root, "", nil, "migrate")
	path := filepath.Join(root, "internal", "project", "settings.go")
	settings := readGenerated(t, root, "internal/project/settings.go")
	broken := strings.Replace(settings, "return orgs.RolePermissions{}\n",
		`return orgs.RolePermissions{Admin: []auth.Permission{"nodot", "orgs.view_organization"}}`+"\n", 1)
	broken = strings.Replace(broken, `"github.com/bon5co/godjango/env"`,
		`"github.com/bon5co/godjango/auth"`+"\n\t"+`"github.com/bon5co/godjango/env"`, 1)
	if broken == settings {
		t.Fatal("the settings file has no OrganizationRoles body to break")
	}
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	command := exec.Command("go", "run", "./cmd/manage", "check")
	command.Dir = root
	command.Env = withoutEnv(os.Environ(), "DATABASE_URL")
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("godjango check passed with bad roles:\n%s", output)
	}
	for _, fragment := range []string{`"nodot"`, `"orgs.view_organization"`, "orgs.roles"} {
		if !strings.Contains(string(output), fragment) {
			t.Errorf("check output does not name %s:\n%s", fragment, output)
		}
	}

	server := exec.Command("go", "run", "./cmd/server", "127.0.0.1:0")
	server.Dir = root
	server.Env = append(withoutEnv(os.Environ(), "DATABASE_URL"), "SESSION_SECRET=test-secret", "DEBUG=true")
	serverOutput, err := server.CombinedOutput()
	if err == nil {
		t.Fatalf("the server started with bad roles:\n%s", serverOutput)
	}
	if !strings.Contains(string(serverOutput), `"nodot"`) || strings.Contains(string(serverOutput), "Listening on") {
		t.Fatalf("server output:\n%s", serverOutput)
	}
}

var csrfField = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)

func TestGeneratedOrgsServerServesTheRootRedirectAndOrganizationPages(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", true})
	manage(t, root, "", nil, "migrate")
	manage(t, root, "root-password\n", nil, "createsuperuser", "--username", "root", "--email", "root@example.com", "--password-stdin")
	exerciseGeneratedOrgsServer(t, root, nil)
}

// runningServer is a generated project's server, built and started on a free
// port, with a client that does not follow redirects and keeps cookies.
type runningServer struct {
	base   string
	client *http.Client
	logs   *bytes.Buffer
}

func (server runningServer) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	response, err := server.client.Get(server.base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

// startGeneratedServer builds the project's cmd/server and runs it against the
// DATABASE_URL-free environment plus env, until the test ends.
func startGeneratedServer(t *testing.T, root string, env []string) runningServer {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "server")
	build := exec.Command("go", "build", "-o", binary, "./cmd/server")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build server: %v\n%s", err, output)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	logs := &bytes.Buffer{}
	server := exec.Command(binary, address)
	server.Dir = root
	server.Env = append(append(withoutEnv(os.Environ(), "DATABASE_URL"), env...), "SESSION_SECRET=test-secret", "DEBUG=true")
	server.Stdout, server.Stderr = logs, logs
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Process.Kill()
		_ = server.Wait()
	})
	base := "http://" + address
	deadline := time.Now().Add(30 * time.Second)
	for {
		response, err := http.Get(base + "/healthz")
		if err == nil {
			_ = response.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start: %v\n%s", err, logs.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	jar, _ := cookiejar.New(nil)
	return runningServer{
		base:   base,
		logs:   logs,
		client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func TestGeneratedServerWithoutOrganizationsRegistersNoOrganizationRoutes(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", false})
	manage(t, root, "", nil, "migrate")
	server := startGeneratedServer(t, root, nil)

	// The framework owns none of these without organizations. "/" is the home
	// page generated into the project.
	if response, body := server.get(t, "/"); response.StatusCode != http.StatusOK || !strings.Contains(body, "<h1>bookshelf</h1>") {
		t.Errorf("GET / = %d, want the generated home page\n%s", response.StatusCode, body)
	}
	for _, path := range []string{"/orgs/", "/o/root/", "/o/root/members/", "/invitations/abc/"} {
		if response, body := server.get(t, path); response.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404 in a project without organizations\n%s", path, response.StatusCode, body)
		}
	}
	// The server itself is fine: the auth pages are there.
	if response, _ := server.get(t, "/accounts/login/"); response.StatusCode != http.StatusOK {
		t.Errorf("GET /accounts/login/ = %d", response.StatusCode)
	}
}

// exerciseGeneratedOrgsServer starts the project's server with env added to a
// DATABASE_URL-free environment and drives it over HTTP as the
// superuser "root" (password "root-password") that the caller created:
// the S12 root redirect, the real login page, the personal organization's
// home, and the pages every slice registers. It is shared by the SQLite test
// and the PostgreSQL integration test.
func exerciseGeneratedOrgsServer(t *testing.T, root string, env []string) {
	t.Helper()
	srv := startGeneratedServer(t, root, env)
	base, client, logs := srv.base, srv.client, srv.logs
	get := func(path string) (*http.Response, string) {
		t.Helper()
		return srv.get(t, path)
	}

	// S12 anonymous.
	if response, _ := get("/"); response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/accounts/login/" {
		t.Fatalf("anonymous / = %d %q", response.StatusCode, response.Header.Get("Location"))
	}
	if response, _ := get("/o/root/"); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous /o/root/ = %d", response.StatusCode)
	}
	// Sign in with the real login page.
	_, page := get("/accounts/login/")
	token := csrfField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("login page has no CSRF token:\n%s", page)
	}
	response, err := client.PostForm(base+"/accounts/login/", url.Values{
		"username": {"root"}, "password": {"root-password"}, "csrf_token": {token[1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("login = %d\n%s", response.StatusCode, logs.String())
	}
	// S12 signed in: to the personal organization, whose home renders.
	if response, _ := get("/"); response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/o/root/" {
		t.Fatalf("signed-in / = %d %q", response.StatusCode, response.Header.Get("Location"))
	}
	response, home := get("/o/root/")
	if response.StatusCode != http.StatusOK || !strings.Contains(home, "<h1>root</h1>") ||
		!strings.Contains(home, "Your role: owner") || !strings.Contains(home, "/o/root/members/") {
		t.Fatalf("home = %d\n%s", response.StatusCode, home)
	}
	if response, _ := get("/o/nobody/"); response.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown organization = %d", response.StatusCode)
	}
	for path, title := range map[string]string{
		"/orgs/":               "<h1>Organizations</h1>",
		"/o/root/members/":     "<h1>Members</h1>",
		"/o/root/invitations/": "<h1>Invitations</h1>",
	} {
		if response, body := get(path); response.StatusCode != http.StatusOK || !strings.Contains(body, title) {
			t.Errorf("%s = %d\n%s", path, response.StatusCode, body)
		}
	}
}
