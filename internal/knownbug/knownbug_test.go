package knownbug

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The fixtures run only when TestExpect starts them.
const fixtureEnv = "GODJANGO_KNOWN_BUG_FIXTURE"

func fixture(t *testing.T) {
	t.Helper()
	if os.Getenv(fixtureEnv) == "" {
		t.Skip("run by TestExpect")
	}
}

func TestFixtureStillBroken(t *testing.T) {
	fixture(t)
	Expect(t, 7, "got 1, want 2")
	t.Error("got 1, want 2")
}

func TestFixtureFixed(t *testing.T) {
	fixture(t)
	Expect(t, 7, "got 1, want 2")
}

func TestFixtureBrokenInAnotherWay(t *testing.T) {
	fixture(t)
	Expect(t, 7, "got 1, want 2")
	t.Error("no such table")
}

func TestFixtureCannotRunHere(t *testing.T) {
	fixture(t)
	Expect(t, 7, "got 1, want 2")
	t.Skip("needs another platform")
}

func TestExpect(t *testing.T) {
	for _, test := range []struct{ name, result, message string }{
		{"TestFixtureStillBroken", "SKIP", "known bug, issue #7"},
		{"TestFixtureFixed", "FAIL", "issue #7 looks fixed"},
		{"TestFixtureBrokenInAnotherWay", "FAIL", "no such table"},
		{"TestFixtureCannotRunHere", "SKIP", "needs another platform"},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+test.name+"$", "-test.v")
			command.Env = append(os.Environ(), fixtureEnv+"=1")
			output, err := command.CombinedOutput()
			if failed := err != nil; failed != (test.result == "FAIL") {
				t.Errorf("exit error = %v, want result %s", err, test.result)
			}
			for _, want := range []string{"--- " + test.result + ": " + test.name + " ", test.message} {
				if !strings.Contains(string(output), want) {
					t.Errorf("output lacks %q:\n%s", want, output)
				}
			}
		})
	}
}
