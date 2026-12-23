package ci

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

func knownBugRead(t *testing.T, name string) string {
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
func TestIssue51HasALicense(t *testing.T) {
	knownbug.Expect(t, 51, "the repository has no LICENSE file")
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
func TestIssue51PinsNoKnownVulnerableVersion(t *testing.T) {
	knownbug.Expect(t, 51, "fixed in 1.26.12")
	for _, name := range []string{"go.mod", "management/scaffold.go", ".github/workflows/ci.yml"} {
		content := knownBugRead(t, name)
		if strings.Contains(content, "1.26.5") {
			t.Errorf("%s pins Go 1.26.5 (fixed in 1.26.12)", name)
		}
	}
	if strings.Contains(knownBugRead(t, "go.mod"), "golang.org/x/text v0.40.0") {
		t.Error("go.mod requires golang.org/x/text v0.40.0 (GO-2026-6629, fixed in v0.41.0)")
	}
}

func TestIssue51ChecksForVulnerabilities(t *testing.T) {
	knownbug.Expect(t, 51, "no CI gate runs govulncheck")
	if !strings.Contains(knownBugRead(t, "scripts/ci.sh"), "govulncheck") {
		t.Error("no CI gate runs govulncheck")
	}
}

// After the tag, @main installs whatever is on the branch.
func TestIssue51ReadmeInstallsAReleasedVersion(t *testing.T) {
	knownbug.Expect(t, 51, "README.md installs @main")
	if strings.Contains(knownBugRead(t, "README.md"), "cmd/godjango@main") {
		t.Error("README.md installs @main")
	}
}
