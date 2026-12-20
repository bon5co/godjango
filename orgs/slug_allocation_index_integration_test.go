//go:build integration

// Destination: orgs/R2F3_slug_allocation_scans_table_test.go, package orgs_test.
//
// Finding R2-F3: the round-1 fix for F2 replaced one indexed equality probe per
// candidate (before: one "SELECT count(*) ... WHERE slug = ?" per candidate,
// each an index lookup) by ONE query that reads every possible candidate of the
// base: "slug = ? OR slug LIKE 'base-%' OR ..." (orgs/store.go:289-316,
// slugsOfBase). A prefix LIKE cannot use the UNIQUE btree index of
// orgs_organizations.slug unless the database collation is "C" (the default
// text_ops index on a libc/ICU collation such as en_US.UTF-8, the normal
// production setting, does not support it), so PostgreSQL answers it with a
// sequential scan over EVERY organization, even when the base is completely
// unused. Every signup (personal-organization hook) and every organization
// creation therefore costs time linear in the total number of organizations,
// where a fresh name used to cost one index probe. Measured on this machine at
// 300,000 organizations: 31 ms and 2,795 buffers per allocation against
// 0.036 ms and 3 buffers for the equality probe.
//
// The test fills the table, then asks PostgreSQL for the plan of every query
// the store runs on orgs_organizations while it allocates a slug for a name
// nobody used. It runs on a database with a non-C collation (check:
// SELECT datcollate FROM pg_database WHERE datname = current_database()).
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR2F3' -v ./orgs/
package orgs_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/uptrace/bun"
)

type r2f3Recorder struct {
	mutex   sync.Mutex
	queries []string
}

func (recorder *r2f3Recorder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (recorder *r2f3Recorder) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.queries = append(recorder.queries, event.Query)
}

func TestR2F3AllocatingAFreshSlugDoesNotScanEveryOrganization(t *testing.T) {
	ctx := context.Background()
	env := orgstest.New(t, orgstest.Postgres())
	olga := env.NewUser("olga")

	if _, err := env.DB.Bun().ExecContext(ctx, `INSERT INTO orgs_organizations (id, name, slug, created_at)
		SELECT gen_random_uuid(), 'filler ' || g, 'filler-' || g, now() FROM generate_series(1, 100000) g`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Bun().ExecContext(ctx, "ANALYZE orgs_organizations"); err != nil {
		t.Fatal(err)
	}

	recorder := &r2f3Recorder{}
	env.DB.Bun().AddQueryHook(recorder)
	created, err := env.Store.CreateOrganization(ctx, orgs.NewOrganization{Name: "A Name Nobody Used", OwnerID: olga.ID})
	if err != nil {
		t.Fatal(err)
	}
	if created.Slug != "a-name-nobody-used" {
		t.Fatalf("slug = %q, want the base itself because nothing is taken", created.Slug)
	}

	recorder.mutex.Lock()
	queries := append([]string(nil), recorder.queries...)
	recorder.mutex.Unlock()
	checked := 0
	for _, query := range queries {
		if !strings.HasPrefix(strings.TrimSpace(query), "SELECT") || !strings.Contains(query, "orgs_organizations") ||
			!strings.Contains(query, "slug") {
			continue
		}
		checked++
		var plan []string
		if err := env.DB.Bun().NewRaw("EXPLAIN "+query).Scan(ctx, &plan); err != nil {
			t.Fatalf("EXPLAIN %s: %v", query, err)
		}
		if text := strings.Join(plan, "\n"); strings.Contains(text, "Seq Scan on orgs_organizations") {
			t.Errorf("allocating the slug of an unused name runs a query that scans all 100000 organizations:\n%s\nplan:\n%s", query, text)
		}
	}
	if checked == 0 {
		t.Fatal("recorded no slug query: the test did not observe the allocation")
	}
}
