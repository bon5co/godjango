package management

import (
	"bytes"
	"context"
	"errors"
	"go/format"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func genFramework(t *testing.T) string {
	t.Helper()
	framework, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return framework
}

// genStandardElements are the first path elements of the standard library of the
// Go that runs the tests.
func genStandardElements(t *testing.T) []string {
	t.Helper()
	output, err := exec.Command("go", "list", "std").Output()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var elements []string
	for _, listed := range strings.Fields(string(output)) {
		element, _, _ := strings.Cut(listed, "/")
		if !seen[element] {
			seen[element] = true
			elements = append(elements, element)
		}
	}
	return elements
}

func TestStartProjectRefusesNamesGoCannotBuildAModuleUnder(t *testing.T) {
	names := append(genStandardElements(t),
		"main", "vendor", "internal", "testdata", "cmd", "go", "net", "builtin",
		"", "BookShelf", "../escape", "has-dash", "_hidden", "1st", "a.b")
	for keyword := token.BREAK; keyword <= token.VAR; keyword++ {
		names = append(names, keyword.String())
	}
	parent := t.TempDir()
	for _, name := range names {
		_, err := (Scaffolder{FrameworkVersion: "v1.0.0"}).StartProject(context.Background(), parent, name)
		var exit *ExitError
		if !errors.As(err, &exit) || exit.Code != ExitUsage {
			t.Errorf("StartProject(%q) = %v, want a refusal with status %d", name, err, ExitUsage)
			continue
		}
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the refusal does not name %q: %v", name, err)
		}
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("a refused startproject created %v (%v)", entries, err)
	}
}

func TestStartProjectAllowsNamesThatOnlyLookReserved(t *testing.T) {
	for _, name := range []string{"documentation", "all", "std", "tool", "work", "test", "example", "gopher", "network", "mainly", "vendors"} {
		if err := checkProjectName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestStartProjectRemovesTheDirectoryItMadeWhenItFails(t *testing.T) {
	// A framework that is not there fails "go mod tidy", after the files have
	// been written.
	scaffolder := Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: filepath.Join(t.TempDir(), "absent")}
	parent := t.TempDir()
	for attempt := 1; attempt <= 2; attempt++ {
		root, err := scaffolder.StartProject(context.Background(), parent, "bookshelf")
		if err == nil || root != "" {
			t.Fatalf("attempt %d: StartProject = %q, %v", attempt, root, err)
		}
		if !strings.Contains(err.Error(), "go mod tidy") {
			t.Fatalf("attempt %d failed for another reason: %v", attempt, err)
		}
		if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
			t.Fatalf("attempt %d left %v behind (%v)", attempt, entries, err)
		}
	}
	// A directory that was there before is not the command's to remove.
	genWrite(t, parent, "bookshelf/notes.txt", "keep")
	_, err := scaffolder.StartProject(context.Background(), parent, "bookshelf")
	if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("StartProject over a directory = %v", err)
	}
	if got := readGenerated(t, parent, "bookshelf/notes.txt"); got != "keep" {
		t.Fatalf("the directory was changed: %q", got)
	}
}

func TestStartProjectCommandReportsARefusedNameAsUsage(t *testing.T) {
	var output bytes.Buffer
	code := ExecuteGlobal(context.Background(), []string{"startproject", "vendor"},
		GlobalOptions{Version: "v1.0.0", WorkingDirectory: t.TempDir()}, Streams{Out: &output, Err: &output})
	if code != ExitUsage {
		t.Fatalf("exit %d, want %d: %s", code, ExitUsage, output.String())
	}
}

// What startproject writes, before any Go tool has run on it.
func TestStartProjectWritesFormattedFilesForItsShape(t *testing.T) {
	for _, shape := range allProjectShapes {
		t.Run(shape.name(), func(t *testing.T) {
			root := t.TempDir()
			scaffolder := Scaffolder{FrameworkVersion: "v1.0.0", Database: shape.database, Orgs: shape.orgs}
			if err := scaffolder.writeProject(root, "bookshelf"); err != nil {
				t.Fatal(err)
			}
			if got := readGenerated(t, root, "go.mod"); !strings.Contains(got, "\ngo 1.26.12\n") {
				t.Errorf("go.mod does not say go 1.26.12:\n%s", got)
			}
			_, err := os.Stat(filepath.Join(root, "internal", "project", "home.go"))
			if shape.orgs != errors.Is(err, os.ErrNotExist) {
				t.Errorf("home.go: %v in a project with organizations=%v", err, shape.orgs)
			}
			err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				content, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				name := strings.TrimPrefix(path, root)
				for _, placeholder := range []string{"ORGS_", "PROJECT_MODULE"} {
					if bytes.Contains(content, []byte(placeholder)) {
						t.Errorf("%s holds %s", name, placeholder)
					}
				}
				if !shape.orgs && (bytes.Contains(content, []byte("orgs")) || bytes.Contains(content, []byte("rganization"))) {
					t.Errorf("%s of a project without organizations mentions them:\n%s", name, content)
				}
				if strings.HasSuffix(path, ".go") {
					formatted, err := format.Source(content)
					if err != nil {
						return err
					}
					if !bytes.Equal(formatted, content) {
						t.Errorf("%s is not gofmt-clean", name)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			sqlite := shape.database == "sqlite"
			site := readGenerated(t, root, "internal/project/site.go")
			services := readGenerated(t, root, "internal/project/services.go")
			settings := readGenerated(t, root, "internal/project/settings.go")
			for file, content := range map[string]string{"site.go": site, "services.go": services} {
				if strings.Contains(content, "database.DefaultSQLiteConfig(") != sqlite {
					t.Errorf("%s opens the wrong database for %s:\n%s", file, shape.database, content)
				}
			}
			if strings.Contains(settings, `env.Secret("sqlite:./db.sqlite")`) != sqlite {
				t.Errorf("the default database address is wrong for %s", shape.database)
			}
			if !strings.Contains(settings, `env.Optional("PORT", &settings.Port, 0)`) {
				t.Error("PORT is not optional with 0 for unset")
			}
			if !strings.Contains(settings, "type HTTPServices = web.SiteServices") {
				t.Error("HTTPServices is not web.SiteServices")
			}
			if strings.Count(settings, "management.SettingsDirectory()") != 2 {
				t.Error("the settings are not loaded from management.SettingsDirectory")
			}
		})
	}
}

// A name that looks like something of Go or of the framework, and that
// startproject accepts, gives a project that builds and whose home page is
// headed by it.
func TestStartProjectBuildsUnderAwkwardNames(t *testing.T) {
	names := []string{
		"documentation", "all", "std", "tool", "work", "test", "example", "c", "cgo",
		"app", "apps", "project", "godjango", "web", "auth", "management", "manage", "server", "new", "error",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, err := (Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: genFramework(t), Database: "sqlite"}).
				StartProject(context.Background(), t.TempDir(), name)
			if err != nil {
				t.Fatal(err)
			}
			if home := readGenerated(t, root, "internal/project/home.go"); !strings.Contains(home, `const name = "`+name+`"`) {
				t.Errorf("the home page is not headed by the name:\n%s", home)
			}
			runGo(t, root, "build", "./...")
			runGo(t, root, "vet", "./...")
		})
	}
}
