//go:build integration

package management

import (
	"bytes"
	"context"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

// Needs psql on PATH. Source: docs/database.md "dbshell opens ... psql for
// PostgreSQL" with the configured DATABASE_URL, which database.Open accepts
// with pgx options (one of them is the fix for a transaction pooler).
func TestIssue82DatabaseShellAcceptsTheDSNTheApplicationAccepts(t *testing.T) {
	knownbug.Expect(t, 82, "invalid URI query parameter")
	for _, option := range []string{"default_query_exec_mode=exec", "pool_max_conns=5"} {
		t.Run(option, func(t *testing.T) {
			dsn := testdb.PostgresDSN(t) + "&" + option
			db, err := database.Open(context.Background(), database.DefaultConfig(dsn))
			if err != nil {
				t.Fatalf("application: %v", err)
			}
			_ = db.Close()
			var out bytes.Buffer
			err = RunDatabaseShell(context.Background(), dsn, []string{"--", "-c", "select 1"}, Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
			if err != nil {
				t.Errorf("dbshell: %v: %s", err, out.String())
			}
		})
	}
}
