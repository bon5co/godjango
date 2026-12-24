//go:build unix

package management

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// docs/database.md: dbshell opens the file the application opens. The path of an
// address is the literal name of the file, and name=value pairs after a "?" are
// options for the driver, not part of the name.
func TestDatabaseShellOpensTheSameSQLiteFile(t *testing.T) {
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
		"sqlite:///srv/my%20app/db.sqlite":     "/srv/my%20app/db.sqlite",
		"sqlite:/srv/client#1/app.sqlite":      "/srv/client#1/app.sqlite",
		"sqlite:/srv/what?/app.sqlite":         "/srv/what?/app.sqlite",
	} {
		var out bytes.Buffer
		if err := RunDatabaseShellForDriver(context.Background(), "sqlite", dsn, nil, Streams{Out: &out, Err: &out}); err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(out.String())
		// Either the plain path, or a file: URI that decodes to it.
		opened := got
		if uri, isURI := strings.CutPrefix(got, "file:"); isURI {
			path, _, _ := strings.Cut(uri, "?")
			decoded, err := url.PathUnescape(strings.TrimPrefix(path, "//"))
			if err != nil {
				t.Fatal(err)
			}
			opened = decoded
		} else if strings.ContainsAny(got, "?#%") {
			t.Logf("%s: plain path %q", dsn, got)
		}
		if opened != file {
			t.Errorf("%s: sqlite3 was given %q, application opens %q", dsn, got, file)
		}
	}
}
