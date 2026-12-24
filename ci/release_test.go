package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readRepositoryFile(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// Without a licence nobody may use, copy or redistribute the module, and
// pkg.go.dev shows only limited information about it. A module version is
// immutable, so v1.0.0 stays unlicensed if the file comes later.
func TestHasALicense(t *testing.T) {
	for _, name := range []string{"LICENSE", "LICENSE.md", "LICENSE.txt"} {
		if _, err := os.Stat(filepath.Join("..", name)); err == nil {
			return
		}
	}
	t.Error("the repository has no LICENSE file")
}

// golang.org/x/text before v0.41.0 is GO-2026-6629. The go line is also the
// toolchain an older Go downloads to build the CLI and every generated project,
// and go1.26.5 has 21 known vulnerabilities the framework's code reaches.
func TestPinsNoKnownVulnerableVersion(t *testing.T) {
	for _, name := range []string{"go.mod", "management/scaffold.go", ".github/workflows/ci.yml"} {
		content := readRepositoryFile(t, name)
		if strings.Contains(content, "1.26.5") {
			t.Errorf("%s pins Go 1.26.5 (fixed in 1.26.12)", name)
		}
	}
	if strings.Contains(readRepositoryFile(t, "go.mod"), "golang.org/x/text v0.40.0") {
		t.Error("go.mod requires golang.org/x/text v0.40.0 (GO-2026-6629, fixed in v0.41.0)")
	}
}

func TestChecksForVulnerabilities(t *testing.T) {
	if !strings.Contains(readRepositoryFile(t, "scripts/ci.sh"), "govulncheck") {
		t.Error("no CI gate runs govulncheck")
	}
}

// After the tag, @main installs whatever is on the branch.
func TestReadmeInstallsAReleasedVersion(t *testing.T) {
	if strings.Contains(readRepositoryFile(t, "README.md"), "cmd/godjango@main") {
		t.Error("README.md installs @main")
	}
}
