package management

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
)

// sqlite3 itself has to read the URI as the same file the application opened.
func TestSQLiteShellOpensAFileWithReservedCharacters(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 is not installed")
	}
	ctx := context.Background()
	for _, name := range []string{"a#b.sqlite", "sales%41.sqlite", "plain name.sqlite"} {
		dsn := "sqlite:" + filepath.Join(t.TempDir(), name) + "?_txlock=deferred"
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
