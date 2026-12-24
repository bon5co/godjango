//go:build unix

package management

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
)

// lateShells puts a psql and a sqlite3 on the PATH that print their first
// argument.
func lateShells(t *testing.T) {
	t.Helper()
	directory := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"psql", "sqlite3"} {
		script := "#!" + shell + "\nprintf '%s' \"$1\"\n"
		if err := os.WriteFile(filepath.Join(directory, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", directory)
}

// psql and sqlite3 read an argument that starts with "-" as an option, so no
// part of an address reaches them as one.
func TestDatabaseShellNeverHandsOverAnAddressThatReadsAsAnOption(t *testing.T) {
	lateShells(t)
	for _, test := range []struct {
		driver, dsn, argument string
	}{
		{"sqlite", "sqlite:-data.sqlite", "./-data.sqlite"},
		{"sqlite", "-data.sqlite", "./-data.sqlite"},
		{"sqlite", "sqlite:--data?_txlock=deferred", "./--data"},
		{"sqlite", "sqlite:-", "./-"},
		// A URI starts with "file:" already.
		{"sqlite", "sqlite:-a#b.sqlite", "file:-a%23b.sqlite"},
		{"sqlite", "sqlite:data-1.sqlite", "data-1.sqlite"},
		{"sqlite", "sqlite:./-data.sqlite", "./-data.sqlite"},
		{"sqlite", "sqlite:/srv/-data.sqlite", "/srv/-data.sqlite"},

		// The name of a database, written as a parameter.
		{"postgres", "-books", "dbname='-books'"},
		{"postgres", "--help", "dbname='--help'"},
		{"postgres", `-it's a \name`, `dbname='-it\'s a \\name'`},
		{"postgres", "books", "books"},
		{"postgres", "my-books", "my-books"},
		{"postgres", "host=db dbname=-books", "host=db dbname=-books"},
		{"postgres", "postgres://-user@-host/-books", "postgres://-user@-host/-books"},
	} {
		var out bytes.Buffer
		err := RunDatabaseShellForDriver(context.Background(), test.driver, test.dsn, nil,
			Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
		if err != nil || out.String() != test.argument {
			t.Errorf("%s %q: the shell was given %q, %v; want %q", test.driver, test.dsn, out.String(), err, test.argument)
		}
	}
}

// libpq knows no parameter that starts with "-".
func TestDatabaseShellRefusesAParameterThatReadsAsAnOption(t *testing.T) {
	lateShells(t)
	for _, dsn := range []string{
		"-o=/tmp/written-by-psql",
		"--help=1 host=db",
		"password=secret -f=/tmp/script",
		"pool_max_conns=2 -L=/tmp/log",
		"host=db -o=/tmp/written-by-psql",
	} {
		var out bytes.Buffer
		err := RunDatabaseShell(context.Background(), dsn, nil, Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
		if !errors.Is(err, errUnreadableAddress) || out.Len() != 0 {
			t.Errorf("%q: error %v, the shell was given %q", dsn, err, out.String())
		}
	}
}

// The file the application opens is the one sqlite3 opens, whatever its name
// starts with.
func TestSQLiteShellOpensAFileWhoseNameStartsWithADash(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed")
	}
	t.Chdir(t.TempDir())
	ctx := context.Background()
	for _, name := range []string{"-data.sqlite", "--data.sqlite", "-help", "-a#b.sqlite"} {
		dsn := "sqlite:" + name
		db, err := database.Open(ctx, database.DefaultSQLiteConfig(dsn))
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Bun().ExecContext(ctx, "CREATE TABLE data_marker (id integer)")
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = RunDatabaseShellForDriver(ctx, "sqlite", dsn, []string{"--", "SELECT name FROM sqlite_master;"},
			Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
		if err != nil || strings.TrimSpace(out.String()) != "data_marker" {
			t.Errorf("%s: sqlite3 printed %q, %v", name, out.String(), err)
		}
	}
}
