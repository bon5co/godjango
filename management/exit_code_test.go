package management

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

// management/global_cli.go declares ExitFailure = 1 and ExitUsage = 2, and every
// built-in command reports a runtime error as ExitFailure. Django does the same
// for a custom command: CommandError exits 1, only argument errors exit 2.
func TestFailingCustomCommandExitsWithFailure(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := ExecuteProject(context.Background(), []string{"importcatalog"}, ProjectOptions{
		WorkingDirectory: t.TempDir(),
		Commands: []Command{{
			Name:    "importcatalog",
			Summary: "Load the supplier catalog",
			Run: func(context.Context, []string, Streams) error {
				return errors.New("supplier database is unreachable")
			},
		}},
	}, Streams{In: &bytes.Buffer{}, Out: &stdout, Err: &stderr})
	if code != ExitFailure {
		t.Fatalf("exit code = %d (ExitUsage = %d), want ExitFailure = %d; stderr = %q",
			code, ExitUsage, ExitFailure, stderr.String())
	}
}
