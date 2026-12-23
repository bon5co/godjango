package management

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// README.md "Quickstart": the project startproject creates is runnable. A name
// it cannot honour must be refused up front.
func TestIssue77AcceptedProjectNameBuilds(t *testing.T) {
	knownbug.Expect(t, 77, "vendor/internal/project must be imported as internal/project")
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	scaffolder := Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: frameworkRoot, Database: "sqlite"}
	root, err := scaffolder.StartProject(context.Background(), t.TempDir(), "vendor")
	if err != nil {
		return // refusing the name is correct
	}
	command := exec.Command("go", "build", "./...")
	command.Dir, command.Env = root, os.Environ()
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("startproject accepted %q, then go build: %v\n%s", "vendor", err, output)
	}
}
