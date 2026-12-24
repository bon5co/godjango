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
)

// An argument list is world readable (ps, /proc/<pid>/cmdline). Django's
// PostgreSQL dbshell passes the password in PGPASSWORD, never in argv
// (django/db/backends/postgresql/client.py). Covers both DSN forms.
func TestDatabaseShellKeepsPasswordOutOfArguments(t *testing.T) {
	directory := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!" + shell + "\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(directory, "psql"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory)

	for name, dsn := range map[string]string{
		"url":           "postgres://app:hunter2-secret@db.example.com:5432/books?sslmode=require",
		"keyword value": "host=db.example.com user=app password=hunter2-secret dbname=books",
	} {
		t.Run(name, func(t *testing.T) {
			var arguments bytes.Buffer
			err := RunDatabaseShell(context.Background(), dsn, nil, Streams{Out: &arguments, Err: &arguments})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(arguments.String(), "hunter2-secret") {
				t.Errorf("password is in the psql argument list: %q", strings.TrimSpace(arguments.String()))
			}
		})
	}
}
