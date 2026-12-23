package database_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
)

// Source: docs/database.md "use ... database.DefaultSQLiteConfig("sqlite:./db.sqlite")
// or an absolute path such as sqlite:///var/lib/example/app.sqlite". A
// configured path must be the file that is opened; '#', '?' and '%' are legal in
// file names and Django opens them literally.
func TestIssue61SQLiteOpensTheConfiguredPath(t *testing.T) {
	knownbug.Expect(t, 61, "SQLite opened")
	// Subtest names carry no special characters: t.TempDir is built from
	// them, and the truncated file must stay inside it.
	for name, directory := range map[string]string{"hash": "client#1", "question": "what?", "percent": "sales%41"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, directory, "app.sqlite")
			if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			// The directory percent-decoding would land in, so the '%' case
			// shows a silent redirect rather than an open error.
			if err := os.MkdirAll(filepath.Join(root, "salesA"), 0o755); err != nil {
				t.Fatal(err)
			}
			db, err := database.Open(context.Background(), database.DefaultSQLiteConfig("sqlite:"+path))
			if err != nil {
				t.Fatalf("Open(%q): %v", path, err)
			}
			defer db.Close()
			if _, err := db.Bun().ExecContext(context.Background(), "CREATE TABLE marker (id integer)"); err != nil {
				t.Fatal(err)
			}
			var opened string
			if err := db.Bun().NewRaw("SELECT file FROM pragma_database_list WHERE name = 'main'").Scan(context.Background(), &opened); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("configured %s, SQLite opened %s", path, opened)
			}
		})
	}
}
