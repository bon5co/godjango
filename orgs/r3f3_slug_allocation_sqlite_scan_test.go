// Destination: orgs/R3F3_slug_allocation_sqlite_scan_test.go, package orgs_test (no build tag; SQLite).
//
// Finding R3-F3: the round-2 fix for R2-F3 (a slug allocation scanned every
// organization) is a PostgreSQL-only index (orgs/migrations/20261220120000_orgs.tx.up.sql,
// text_pattern_ops). The SQLite migration (orgs/migrations/20261220120000_orgs.sqlite.up.sql)
// got nothing: SQLite's LIKE optimisation needs a NOCASE index or
// case_sensitive_like, and the UNIQUE index on slug is BINARY, so the one query
// slugsOfBase runs ("slug = 'base' OR slug LIKE 'base-%' OR ...", orgs/store.go:289-316)
// reads the whole index of every organization for every signup and every
// organization created without a slug, even when the base is unused. --db sqlite
// is a supported backend of generated --orgs projects.
//
// The test fills the table, then asks SQLite for the plan of every slug query
// the store runs while it allocates the slug of a name nobody used.
//
// Run (from the checkout root, at 44591f0c89f0897c1e99c74ae20966a148edaa50):
//
//	cp /Volumes/ks2tb/Projects/godjango_runs/orgs/review-3/failing-tests/R3F3_slug_allocation_sqlite_scan_test.go orgs/
//	go test -count=1 -run 'TestR3F3' -v ./orgs/
//	rm orgs/R3F3_slug_allocation_sqlite_scan_test.go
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

type r3f3Recorder struct {
	mutex   sync.Mutex
	queries []string
}

func (recorder *r3f3Recorder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (recorder *r3f3Recorder) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.queries = append(recorder.queries, event.Query)
}

func TestR3F3AllocatingAFreshSlugDoesNotScanEveryOrganizationOnSQLite(t *testing.T) {
	ctx := context.Background()
	env := orgstest.New(t)
	olga := env.NewUser("olga")

	if _, err := env.DB.Bun().ExecContext(ctx, `INSERT INTO orgs_organizations (id, name, slug, created_at)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		SELECT 'filler-id-' || i, 'filler ' || i, 'filler-' || i, datetime('now') FROM n`); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Bun().ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatal(err)
	}

	recorder := &r3f3Recorder{}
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
		var plan []struct {
			ID      int    `bun:"id"`
			Parent  int    `bun:"parent"`
			Notused int    `bun:"notused"`
			Detail  string `bun:"detail"`
		}
		if err := env.DB.Bun().NewRaw("EXPLAIN QUERY PLAN "+query).Scan(ctx, &plan); err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN %s: %v", query, err)
		}
		for _, row := range plan {
			if strings.HasPrefix(row.Detail, "SCAN orgs_organizations") {
				t.Errorf("allocating the slug of an unused name runs a query that reads every organization:\n%s\nplan: %s", query, row.Detail)
			}
		}
	}
	if checked == 0 {
		t.Fatal("recorded no slug query: the test did not observe the allocation")
	}
}
