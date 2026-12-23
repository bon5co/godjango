package management_test

import (
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/management"
)

// `startapp` in an --orgs project must not regenerate a registry that cannot
// compile (management CLI: startapp adds an app to a working project). Refusing
// the name is fine; importing two packages called "orgs" in one file is not.
func TestIssue66StartAppInAnOrgsProjectKeepsTheRegistryCompilable(t *testing.T) {
	knownbug.Expect(t, 66, "under the one name \"orgs\"")
	root := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":    "module example.com/shelf\n\ngo 1.26.5\n",
		".godjango": "project=shelf\norgs=true\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, directory := range []string{"apps", "internal/project"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := (management.Scaffolder{}).StartApp(root, "orgs"); err != nil {
		t.Logf("startapp orgs refused: %v", err)
		return
	}
	registry := filepath.Join(root, "internal", "project", "apps.go")
	file, err := parser.ParseFile(token.NewFileSet(), registry, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, imported := range file.Imports {
		importPath, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		name := path.Base(importPath)
		if imported.Name != nil {
			name = imported.Name.Name
		}
		if other, clash := seen[name]; clash {
			t.Fatalf("apps.go imports %q and %q under the one name %q: the project no longer compiles", other, importPath, name)
		}
		seen[name] = importPath
	}
}
