package orgs

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/uptrace/bun"
)

// On SQLite slugsOfBase asks for the candidates of a base as a range on the
// unique index of slug (slug >= 'prefix-' AND slug < 'prefix.'), because SQLite
// does not use that index for LIKE (R3-F3). These tests pin what the range
// matches at its edges and that every query it runs is served by the index.

func TestSlugsOfBaseOnSQLiteMatchesExactlyTheBaseAndThePrefixRange(t *testing.T) {
	fixture := newAllocationFixture(t)
	// '-' is 0x2D and '.' is 0x2E, the characters that bound the range; ',' is
	// 0x2C and '/' is 0x2F lie just outside it. The uppercase and underscore
	// rows are what LIKE treats loosely: case-insensitively and as a wildcard.
	fixture.seed(t,
		"acme", "acme-2", "acme-10", "acme-corp", "acme-", "acme--x",
		"acme.2", "acme,2", "acme/2", "acme_2", "acmex", "acm", "ACME-2", "Acme", "acme2",
	)

	taken, err := slugsOfBase(context.Background(), fixture.db, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"acme", "acme-2", "acme-10", "acme-corp", "acme-", "acme--x"} {
		if _, ok := taken[want]; !ok {
			t.Errorf("slugsOfBase(acme) lacks %q: %v", want, taken)
		}
	}
	for _, unwanted := range []string{"acme.2", "acme,2", "acme/2", "acme_2", "acmex", "acm", "ACME-2", "Acme", "acme2"} {
		if _, ok := taken[unwanted]; ok {
			t.Errorf("slugsOfBase(acme) returned %q, which does not begin with %q or equal the base", unwanted, "acme-")
		}
	}
}

type slugRangeRecorder struct {
	mutex   sync.Mutex
	queries []string
}

func (recorder *slugRangeRecorder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (recorder *slugRangeRecorder) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	recorder.queries = append(recorder.queries, event.Query)
}

func TestSlugsOfBaseOnSQLiteIsServedByTheIndexForEveryCutOfALongBase(t *testing.T) {
	ctx := context.Background()
	fixture := newAllocationFixture(t)
	if _, err := fixture.db.ExecContext(ctx, `INSERT INTO orgs_organizations (id, name, slug, created_at)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		SELECT 'filler-id-' || i, 'filler ' || i, 'filler-' || i, datetime('now') FROM n`); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatal(err)
	}

	// A 50 character base is cut differently at every suffix length, so the
	// query carries one range per distinct cut (S4a), not just one.
	long := strings.Repeat("a", SlugMaxLength)
	recorder := &slugRangeRecorder{}
	fixture.db.AddQueryHook(recorder)
	if _, err := slugsOfBase(ctx, fixture.db, long); err != nil {
		t.Fatal(err)
	}
	recorder.mutex.Lock()
	queries := append([]string(nil), recorder.queries...)
	recorder.mutex.Unlock()
	if len(queries) != 1 {
		t.Fatalf("slugsOfBase ran %d queries, want 1: %q", len(queries), queries)
	}
	if got := strings.Count(queries[0], "slug >="); got != slugSuffixDigits {
		t.Fatalf("the query has %d ranges, want one per suffix length (%d): %s", got, slugSuffixDigits, queries[0])
	}
	var plan []struct {
		ID      int    `bun:"id"`
		Parent  int    `bun:"parent"`
		Notused int    `bun:"notused"`
		Detail  string `bun:"detail"`
	}
	if err := fixture.db.NewRaw("EXPLAIN QUERY PLAN "+queries[0]).Scan(ctx, &plan); err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s: %v", queries[0], err)
	}
	searched := false
	for _, row := range plan {
		if strings.HasPrefix(row.Detail, "SCAN orgs_organizations") {
			t.Errorf("the slug query of a long base reads every organization:\n%s\nplan: %s", queries[0], row.Detail)
		}
		if strings.HasPrefix(row.Detail, "SEARCH orgs_organizations") {
			searched = true
		}
	}
	if !searched {
		t.Errorf("the plan of the slug query has no SEARCH of orgs_organizations: %+v", plan)
	}
}
