//go:build integration

// Destination: auth/R3F2_runintx_default_isolation_integration_test.go, package auth_test.
//
// Finding R3-F2: auth.BunStore.RunInTx (auth/bun_store.go:375-386) now opens
// every transaction READ COMMITTED on PostgreSQL, whether or not the store has a
// user-created hook. Before round 2 it passed nil options, so the transaction ran
// at the database's default_transaction_isolation, which is what an application
// that sets the default to SERIALIZABLE (the usual way to get serializable
// guarantees for its own multi-statement logic without changing every call site)
// relied on. Only a store with a hook needs READ COMMITTED (S3f: the
// personal-organization hook reads before the user row commits); a store with no
// hook gets a silent downgrade of an existing public API, with no error and no
// opt-out (docs/organizations.md: "RunInTx takes no options").
//
// The test is observable from outside the transaction: a SERIALIZABLE
// transaction that reads holds SIReadLock predicate locks, visible in pg_locks
// from another connection; a READ COMMITTED one holds none. The control (a plain
// transaction at the database default) proves the observation works.
//
// Run (from the checkout root, at 44591f0c89f0897c1e99c74ae20966a148edaa50):
//
//	cp /Volumes/ks2tb/Projects/godjango_runs/orgs/review-3/failing-tests/R3F2_runintx_default_isolation_integration_test.go auth/
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR3F2' -v ./auth/
//	rm auth/R3F2_runintx_default_isolation_integration_test.go
package auth_test

import (
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestR3F2RunInTxOfAStoreWithoutHooksKeepsTheDatabaseDefaultIsolation(t *testing.T) {
	ctx := context.Background()
	base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("default_transaction_isolation", "serializable")
	parsed.RawQuery = query.Encode()
	t.Setenv("GODJANGO_TEST_DATABASE_URL", parsed.String())
	db := testdb.Postgres(t, auth.App)

	var level string
	if err := db.Bun().NewRaw("SHOW default_transaction_isolation").Scan(ctx, &level); err != nil || level != "serializable" {
		t.Fatalf("default_transaction_isolation = %q err %v, want serializable: the setting did not reach the database", level, err)
	}
	predicateLocks := func() int {
		var n int
		if err := db.Bun().NewRaw(`SELECT count(*) FROM pg_locks WHERE mode = 'SIReadLock'
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(ctx, &n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Control: a transaction at the database default that reads holds predicate locks.
	control, err := db.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var users int
	if err := control.NewRaw("SELECT count(*) FROM auth_users").Scan(ctx, &users); err != nil {
		t.Fatal(err)
	}
	if got := predicateLocks(); got == 0 {
		t.Fatal("control: a SERIALIZABLE transaction that read holds no SIReadLock, the observation does not work")
	}
	if err := control.Rollback(); err != nil {
		t.Fatal(err)
	}

	// The store has no user-created hook, so nothing in it needs READ COMMITTED.
	store := auth.NewBunStore(db)
	err = store.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
		if _, err := tx.UserByUsername(ctx, "nobody"); err == nil {
			t.Fatal("unexpected user")
		}
		if got := predicateLocks(); got == 0 {
			t.Error("auth.BunStore.RunInTx of a store without hooks ran READ COMMITTED although default_transaction_isolation is serializable: the application's default was replaced")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
