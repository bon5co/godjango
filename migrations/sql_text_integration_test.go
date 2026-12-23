//go:build integration

package migrations_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// A migration is executed as it is written: a blank line inside a quoted string
// or a function body is data.
func TestPostgresMigrationTextReachesTheDatabaseUnchanged(t *testing.T) {
	const text = "first paragraph\n\nsecond paragraph\n   \nthird"
	ctx := context.Background()
	db := testdb.Postgres(t, auth.App)
	runner := testdb.Runner(t, db, fixtureApp{name: "pages", migrations: fstest.MapFS{
		"20261223000000_pages.tx.up.sql": {Data: []byte(
			"CREATE TABLE pages (body text NOT NULL);\nINSERT INTO pages (body) VALUES ('" + text + "');\n" +
				"CREATE FUNCTION page_footer() RETURNS text LANGUAGE sql AS $body$\nSELECT '" + text + "'\n$body$;\n")},
		"20261223000000_pages.tx.down.sql": {Data: []byte("DROP FUNCTION page_footer();\nDROP TABLE pages;\n")},
	}})
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	for name, query := range map[string]string{
		"inserted row":  "SELECT body FROM pages",
		"function body": "SELECT page_footer()",
	} {
		var got string
		if err := db.Bun().NewRaw(query).Scan(ctx, &got); err != nil {
			t.Fatal(err)
		}
		if got != text {
			t.Errorf("%s = %q, want %q", name, got, text)
		}
	}
}
