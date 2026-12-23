//go:build unix

package management

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// Source: docs/database.md "dbshell opens sqlite3 for a SQLite URL". Both DSNs
// below are accepted by database.Open, which reads them as URIs: parameters
// are options and %20 is a space. dbshell hands the raw text to sqlite3 as a
// file name.
func TestIssue82DatabaseShellOpensTheSameSQLiteFile(t *testing.T) {
	knownbug.Expect(t, 82, "sqlite3 was given")
	directory := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!" + shell + "\nprintf '%s\\n' \"$1\"\n"
	if err := os.WriteFile(filepath.Join(directory, "sqlite3"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory)
	for dsn, file := range map[string]string{
		"sqlite:./db.sqlite?_txlock=immediate": "./db.sqlite",
		"sqlite:///srv/my%20app/db.sqlite":     "/srv/my app/db.sqlite",
	} {
		var out bytes.Buffer
		if err := RunDatabaseShellForDriver(context.Background(), "sqlite", dsn, nil, Streams{Out: &out, Err: &out}); err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(out.String())
		// Either the plain path or a file: URI sqlite3 decodes the same way.
		if got != file && !strings.HasPrefix(got, "file:") {
			t.Errorf("%s: sqlite3 was given %q, application opens %q", dsn, got, file)
		}
	}
}
