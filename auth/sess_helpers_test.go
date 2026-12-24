package auth_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/project"
)

// sessDialects are the databases these tests run on. The integration build adds
// PostgreSQL.
var sessDialects = map[string]func(testing.TB, ...project.App) *database.DB{"sqlite": testdb.SQLite}

func sessEachDatabase(t *testing.T, run func(t *testing.T, db *database.DB, store *auth.BunStore)) {
	t.Helper()
	for name, open := range sessDialects {
		t.Run(name, func(t *testing.T) {
			db := open(t, auth.App)
			run(t, db, auth.NewBunStore(db))
		})
	}
}

func sessCount(t *testing.T, db *database.DB, table string) int {
	t.Helper()
	var count int
	if err := db.Bun().NewRaw("SELECT count(*) FROM "+table).Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}
