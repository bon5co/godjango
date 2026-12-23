package management

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// The command is "Run project unit tests" and, like Django's "manage.py test -v
// 2", a flag on its own must not change which tests are selected. A generated
// project has no Go file at its root, so "go test -v" there tests nothing.
func TestIssue84FlagsWithoutPackagesStillTestTheProject(t *testing.T) {
	knownbug.Expect(t, 84, "godjango test [-v]")
	root := t.TempDir()
	for name, content := range map[string]string{
		ProjectMarker:              "module=shelf\n",
		"go.mod":                   "module shelf\n\ngo 1.26.5\n",
		"apps/books/books.go":      "package books\n",
		"apps/books/books_test.go": "package books\n\nimport \"testing\"\n\nfunc TestBooks(t *testing.T) {}\n",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"-v"}, {"--", "-count=1"}} {
		var stdout, stderr bytes.Buffer
		if err := RunUnitTests(context.Background(), root, args, Streams{Out: &stdout, Err: &stderr}); err != nil {
			t.Errorf("godjango test %v: %v\n%s%s", args, err, stdout.String(), stderr.String())
		}
	}
}
