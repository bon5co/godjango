package management

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// StartProject defers "remove the project directory on error". Source of the
// intent: that deferred cleanup itself, and the plain invariant that a command
// that failed can be run again.
func TestIssue77FailedStartProjectLeavesNothingBehind(t *testing.T) {
	knownbug.Expect(t, 77, "directory left behind")
	// The same happens offline or behind a broken module proxy: any failure of
	// "go mod tidy". An empty PATH is the cheapest way to make it fail.
	t.Setenv("PATH", t.TempDir())
	parent := t.TempDir()
	scaffolder := Scaffolder{FrameworkVersion: "v1.0.0"}
	if _, err := scaffolder.StartProject(context.Background(), parent, "bookshelf"); err == nil {
		t.Fatal("StartProject succeeded without a Go toolchain")
	}
	if _, err := os.Stat(filepath.Join(parent, "bookshelf")); !errors.Is(err, os.ErrNotExist) {
		entries, _ := os.ReadDir(filepath.Join(parent, "bookshelf"))
		_, retry := scaffolder.StartProject(context.Background(), parent, "bookshelf")
		t.Fatalf("directory left behind with %d entries (%v); running the command again: %v", len(entries), entries, retry)
	}
}
