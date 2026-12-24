package docs_test

import (
	"strings"
	"testing"
)

// docs/ci.md: the tests that drive a pseudo-terminal are skipped without
// expect, so the Race job installs it before it runs the tests.
func TestRaceJobInstallsExpectBeforeTheTests(t *testing.T) {
	workflow := docRead(t, "../.github/workflows/ci.yml")
	_, race, found := strings.Cut(workflow, "\n  race:\n")
	race, _, more := strings.Cut(race, "\n  generated:\n")
	if !found || !more {
		t.Fatal("the workflow has no race job followed by a generated job")
	}
	before, _, runs := strings.Cut(race, "scripts/ci.sh race")
	if !runs {
		t.Fatal("the Race job does not run scripts/ci.sh race")
	}
	install := "sudo apt-get update && sudo apt-get install --yes --no-install-recommends expect\n"
	if !strings.Contains(before, install) {
		t.Error("the Race job does not install expect before the tests")
	}
	if !strings.Contains(strings.Join(strings.Fields(docRead(t, "ci.md")), " "), "The Race job installs it before the tests") {
		t.Error("docs/ci.md does not say that the Race job installs expect")
	}
}
