package auth_test

import (
	"context"
	"os"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/uptrace/bun"
)

// docs/organizations.md: "InsertUser inserts the user and runs every hook ... in
// one database transaction. A hook error rolls the whole thing back, including
// the hook's own writes, and Manager.CreateUser returns it." (S10a: if the
// personal organization cannot be created, no user row exists afterwards.)
//
// Inside RunInTx that transaction is a savepoint. Here the deadline of one row
// of an import passes while the hooks run; the application skips the row and
// commits the rest.
func TestIssue73CreateUserThatFailedInsideRunInTxLeavesNoUser(t *testing.T) {
	knownbug.Expect(t, 73, "yet 1 user row(s) and 0 organization(s) were committed")
	for _, dialect := range []string{"sqlite", "postgres"} {
		if dialect == "postgres" && os.Getenv("GODJANGO_TEST_DATABASE_URL") == "" {
			continue
		}
		t.Run(dialect, func(t *testing.T) {
			open := testdb.SQLite
			if dialect == "postgres" {
				open = testdb.Postgres
			}
			db := open(t, auth.App, orgs.App)
			var deadline context.CancelFunc
			store := auth.NewBunStore(db,
				// Stands for the deadline passing between the insert and the hooks.
				auth.WithUserCreatedHook(func(context.Context, bun.IDB, *auth.User) error { deadline(); return nil }),
				auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()),
			)
			var createErr error
			err := store.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
				row, cancel := context.WithCancel(ctx)
				defer cancel()
				deadline = cancel
				_, createErr = auth.NewManager(tx, auth.NewPasswordHasher()).CreateUser(row, auth.CreateUserOptions{Username: "ann", Email: "a@example.com"})
				return nil // skip the row, keep the others
			})
			if err != nil {
				t.Fatal(err)
			}
			if createErr == nil {
				t.Fatal("setup: CreateUser reported success")
			}
			var users, organizations int
			if err := db.Bun().NewRaw("SELECT count(*) FROM auth_users").Scan(context.Background(), &users); err != nil {
				t.Fatal(err)
			}
			if err := db.Bun().NewRaw("SELECT count(*) FROM orgs_organizations").Scan(context.Background(), &organizations); err != nil {
				t.Fatal(err)
			}
			if users != 0 {
				t.Errorf("CreateUser failed with %q, yet %d user row(s) and %d organization(s) were committed", createErr, users, organizations)
			}
		})
	}
}
