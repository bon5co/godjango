//go:build sqlite_integration

package migrations_test

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func applyPages(t *testing.T, up string) (string, error) {
	t.Helper()
	ctx := context.Background()
	db := testdb.SQLite(t, auth.App)
	runner := testdb.Runner(t, db, fixtureApp{name: "pages", migrations: fstest.MapFS{
		"20261223000000_pages.tx.up.sql":   {Data: []byte(up)},
		"20261223000000_pages.tx.down.sql": {Data: []byte("DROP TABLE pages;")},
	}})
	if _, err := runner.Apply(ctx); err != nil {
		return "", err
	}
	var body string
	if err := db.Bun().NewRaw("SELECT body FROM pages").Scan(ctx, &body); err != nil {
		t.Fatal(err)
	}
	return body, nil
}

// A migration is executed as it is written. Only the line ending is
// normalised, so a CRLF checkout seeds the same text as an LF one.
func TestSQLiteMigrationTextReachesTheDatabaseUnchanged(t *testing.T) {
	const create = "CREATE TABLE pages (body text NOT NULL);\n"
	const text = "first paragraph\n\nsecond paragraph\n   \nthird"
	long := strings.Repeat("a", 200_000)
	for _, test := range []struct{ name, up, want string }{
		{"blank lines inside a string", create + "INSERT INTO pages VALUES ('" + text + "');\n", text},
		{"CRLF line endings", strings.ReplaceAll(create+"INSERT INTO pages VALUES ('"+text+"');\n", "\n", "\r\n"), text},
		{"a line over 64 KiB", create + "INSERT INTO pages VALUES ('" + long + "');\n", long},
		{"statements cut at --bun:split", create + "--bun:split\n\n--bun:split\nINSERT INTO pages VALUES ('split');", "split"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := applyPages(t, test.up)
			if err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("stored %d characters %.60q, want %d characters %.60q", len(got), got, len(test.want), test.want)
			}
		})
	}
}

func TestSQLiteMigrationWithAnUnknownDirectiveFails(t *testing.T) {
	_, err := applyPages(t, "CREATE TABLE pages (body text NOT NULL);\n--bun:splt\nINSERT INTO pages VALUES ('x');\n")
	if err == nil || !strings.Contains(err.Error(), "--bun:splt") {
		t.Fatalf("Apply() error = %v, want one naming the directive", err)
	}
}
