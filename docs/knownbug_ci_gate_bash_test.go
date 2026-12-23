package docs_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// README.md and docs/ci.md: every gate is available locally through
// scripts/ci.sh. macOS ships bash 3.2 as /bin/bash. git, gofmt and go are
// stubbed, so only the script itself is exercised.
func TestIssue84FormatGateRunsWithTheSystemBash(t *testing.T) {
	knownbug.Expect(t, 84, "mapfile: command not found")
	version, err := exec.Command("/bin/bash", "-c", "echo $BASH_VERSINFO").Output()
	if err != nil || strings.TrimSpace(string(version)) >= "4" {
		t.Skipf("/bin/bash is not 3.x here (%q, %v)", version, err)
	}
	stubs := t.TempDir()
	for name, script := range map[string]string{"git": "[ \"$1\" = ls-files ] && echo main.go\nexit 0", "gofmt": "exit 0", "go": "exit 0"} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("/bin/bash", "../scripts/ci.sh", "format")
	command.Env = append(os.Environ(), "PATH="+stubs+":/usr/bin:/bin")
	if out, err := command.CombinedOutput(); err != nil {
		t.Errorf("scripts/ci.sh format: %v\n%s", err, out)
	}
}
