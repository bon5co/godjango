package orgs

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/google/uuid"
	"github.com/uptrace/bun"
)

// S4a allocation: one query reads every taken candidate of a base, the lowest
// free suffix is found in memory, and a lost race moves on to a candidate not
// tried before, with no cap.

func TestSlugCandidate(t *testing.T) {
	long50 := strings.Repeat("a", 50)
	for _, test := range []struct {
		base string
		n    int
		want string
	}{
		{"acme", 0, "acme"},
		{"acme", 1, "acme"},
		{"acme", 2, "acme-2"},
		{"acme", 10, "acme-10"},
		{"acme", 123456, "acme-123456"},
		{long50, 1, long50},
		{long50, 2, long50[:48] + "-2"},
		{long50, 9, long50[:48] + "-9"},
		{long50, 10, long50[:47] + "-10"},
		{long50, 100, long50[:46] + "-100"},
		{strings.Repeat("a", 47), 2, strings.Repeat("a", 47) + "-2"},
		{strings.Repeat("a", 47), 10, strings.Repeat("a", 47) + "-10"},
		{strings.Repeat("a", 47), 100, strings.Repeat("a", 46) + "-100"},
	} {
		got := slugCandidate(test.base, test.n)
		if got != test.want {
			t.Errorf("slugCandidate(%d chars, %d) = %q, want %q", len(test.base), test.n, got, test.want)
		}
		if test.n >= 1 && len(got) > SlugMaxLength {
			t.Errorf("slugCandidate(%d chars, %d) is %d characters, over %d", len(test.base), test.n, len(got), SlugMaxLength)
		}
	}
}

func slugSet(slugs ...string) map[string]struct{} {
	taken := map[string]struct{}{}
	for _, slug := range slugs {
		taken[slug] = struct{}{}
	}
	return taken
}

func TestLowestFreeSlug(t *testing.T) {
	long50 := strings.Repeat("a", 50)
	candidates := func(base string, through int) []string {
		var slugs []string
		for n := 1; n <= through; n++ {
			slugs = append(slugs, slugCandidate(base, n))
		}
		return slugs
	}
	for _, test := range []struct {
		name  string
		base  string
		taken map[string]struct{}
		want  string
	}{
		{"nothing taken", "acme", slugSet(), "acme"},
		{"base taken", "acme", slugSet("acme"), "acme-2"},
		{"lowest gap, not the next after the highest", "acme", slugSet("acme", "acme-3", "acme-4"), "acme-2"},
		{"gap further up", "acme", slugSet("acme", "acme-2", "acme-4"), "acme-3"},
		{"base free while suffixes are taken", "acme", slugSet("acme-2", "acme-3"), "acme"},
		{"other slugs sharing the prefix do not count", "acme", slugSet("acme", "acme-corp", "acme-2x", "acmex", "acme--2", "acme-02", "acme-2-2"), "acme-2"},
		{"leading-zero suffix is not the candidate", "acme", slugSet("acme", "acme-02"), "acme-2"},
		{"through two digits", "org", slugSet(candidates("org", 11)...), "org-12"},
		{"fifty character base crossing nine to ten", long50, slugSet(candidates(long50, 9)...), long50[:47] + "-10"},
		{"fifty character base after ten", long50, slugSet(candidates(long50, 10)...), long50[:47] + "-11"},
		{"fifty character base, only the one-digit cuts taken", long50, slugSet(long50, long50[:48]+"-2"), long50[:48] + "-3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := lowestFreeSlug(test.base, test.taken); got != test.want {
				t.Fatalf("lowestFreeSlug = %q, want %q", got, test.want)
			}
		})
	}
}

// queryCounter counts the queries whose text contains every marker.
type queryCounter struct {
	markers []string
	count   atomic.Int64
}

func (counter *queryCounter) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (counter *queryCounter) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	for _, marker := range counter.markers {
		if !strings.Contains(event.Query, marker) {
			return
		}
	}
	counter.count.Add(1)
}

// allocationFixture is a migrated SQLite database with one user to own the
// organizations a test creates.
type allocationFixture struct {
	db    *bun.DB
	owner string
}

func newAllocationFixture(t *testing.T) *allocationFixture {
	t.Helper()
	db := testdb.SQLite(t, auth.App, App)
	manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
	owner, err := manager.CreateUser(context.Background(), auth.CreateUserOptions{Username: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	return &allocationFixture{db: db.Bun(), owner: owner.ID}
}

// seed inserts organizations with these slugs.
func (fixture *allocationFixture) seed(t *testing.T, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		if _, err := fixture.db.NewRaw(
			"INSERT INTO orgs_organizations (id, name, slug, created_at) VALUES (?, ?, ?, CURRENT_TIMESTAMP)",
			uuid.NewString(), slug, slug,
		).Exec(context.Background()); err != nil {
			t.Fatalf("seed %q: %v", slug, err)
		}
	}
}

func (fixture *allocationFixture) slugs(t *testing.T) map[string]struct{} {
	t.Helper()
	var slugs []string
	if err := fixture.db.NewRaw("SELECT slug FROM orgs_organizations").Scan(context.Background(), &slugs); err != nil {
		t.Fatal(err)
	}
	return slugSet(slugs...)
}

func TestSlugsOfBaseIsOneQueryAndFindsEveryTakenCandidate(t *testing.T) {
	fixture := newAllocationFixture(t)
	long50 := strings.Repeat("a", 50)
	var seeded []string
	seeded = append(seeded, "acme", "acme-2", "acme-3", "acme-10", "acme-99", "acme-100", "acme-corp", "acmex", "other", "org")
	for n := 1; n <= 12; n++ {
		seeded = append(seeded, slugCandidate(long50, n))
	}
	fixture.seed(t, seeded...)

	counter := &queryCounter{markers: []string{"orgs_organizations"}}
	fixture.db.AddQueryHook(counter)

	acme, err := slugsOfBase(context.Background(), fixture.db, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"acme", "acme-2", "acme-3", "acme-10", "acme-99", "acme-100"} {
		if _, ok := acme[want]; !ok {
			t.Errorf("slugsOfBase(acme) lacks %q: %v", want, acme)
		}
	}
	for _, unwanted := range []string{"acmex", "other", "org"} {
		if _, ok := acme[unwanted]; ok {
			t.Errorf("slugsOfBase(acme) returned unrelated %q", unwanted)
		}
	}

	long, err := slugsOfBase(context.Background(), fixture.db, long50)
	if err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 12; n++ {
		if _, ok := long[slugCandidate(long50, n)]; !ok {
			t.Errorf("slugsOfBase(50 characters) lacks candidate %d, %q", n, slugCandidate(long50, n))
		}
	}
	if got := lowestFreeSlug(long50, long); got != slugCandidate(long50, 13) {
		t.Errorf("lowest free of the long base = %q, want %q", got, slugCandidate(long50, 13))
	}
	if got := counter.count.Load(); got != 2 {
		t.Errorf("two slugsOfBase calls issued %d queries on orgs_organizations, want 2 (one each)", got)
	}
}

func TestCreateOrganizationIssuesOneSlugQueryWhateverIsTaken(t *testing.T) {
	var counts []int64
	for _, taken := range []int{0, 1, 5, 150} {
		fixture := newAllocationFixture(t)
		slugs := []string{}
		for n := 1; n <= taken; n++ {
			slugs = append(slugs, slugCandidate("org", n))
		}
		fixture.seed(t, slugs...)
		counter := &queryCounter{markers: []string{"SELECT", "orgs_organizations"}}
		fixture.db.AddQueryHook(counter)
		created, err := createOrganization(context.Background(), fixture.db, nowForTest(), createParams{
			Name: "山田", SlugBase: SlugFromName("山田"), OwnerID: fixture.owner,
		})
		if err != nil {
			t.Fatalf("%d taken: %v", taken, err)
		}
		if want := slugCandidate("org", taken+1); created.Slug != want {
			t.Errorf("%d taken: slug %q, want %q", taken, created.Slug, want)
		}
		counts = append(counts, counter.count.Load())
	}
	for index, count := range counts {
		if count != 1 {
			t.Errorf("run %d issued %d selects on orgs_organizations, want exactly 1 whatever number of suffixes are taken (%v)", index, count, counts)
		}
	}
}

// A creator whose reads cannot see what concurrent creators committed (the
// personal-organization hook under a REPEATABLE READ default, where the
// user-creation transaction's snapshot is older than the winners) must still
// get a slug: every lost candidate is ruled out, so each retry tries a new
// one, and there is no cap to run into.
func TestCreateOrganizationRetriesPastEveryLostCandidateWithoutCap(t *testing.T) {
	const taken = 60 // three times the old cap of 20
	fixture := newAllocationFixture(t)
	slugs := []string{}
	for n := 1; n <= taken; n++ {
		slugs = append(slugs, slugCandidate("org", n))
	}
	fixture.seed(t, slugs...)

	reads := 0
	stale := func(context.Context, bun.IDB, string) (map[string]struct{}, error) {
		reads++
		return slugSet(), nil // a snapshot from before any of them
	}
	created, err := createOrganization(context.Background(), fixture.db, nowForTest(), createParams{
		Name: "山田", SlugBase: "org", OwnerID: fixture.owner, listTaken: stale,
	})
	if err != nil {
		t.Fatalf("createOrganization with a stale view of %d taken slugs: %v", taken, err)
	}
	if want := slugCandidate("org", taken+1); created.Slug != want {
		t.Errorf("slug = %q, want the lowest free %q", created.Slug, want)
	}
	if want := taken + 1; reads != want {
		t.Errorf("slug reads = %d, want %d (the first, then one per lost candidate)", reads, want)
	}
	if got := fixture.slugs(t); len(got) != taken+1 {
		t.Errorf("%d organizations after, want %d", len(got), taken+1)
	}
}

// A candidate that is free when read and taken by the time of the insert: the
// retry reads again, sees the winner and takes the next one.
func TestCreateOrganizationRetryAfterARaceTakesTheNextFreeSuffix(t *testing.T) {
	fixture := newAllocationFixture(t)
	fixture.seed(t, "org", "org-2")
	reads := 0
	racing := func(ctx context.Context, idb bun.IDB, base string) (map[string]struct{}, error) {
		reads++
		taken, err := slugsOfBase(ctx, idb, base)
		if reads == 1 {
			// Between this read and the insert, another creator takes org-3.
			fixture.seed(t, "org-3")
		}
		return taken, err
	}
	created, err := createOrganization(context.Background(), fixture.db, nowForTest(), createParams{
		Name: "山田", SlugBase: "org", OwnerID: fixture.owner, listTaken: racing,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Slug != "org-4" {
		t.Errorf("slug = %q, want org-4", created.Slug)
	}
	if reads != 2 {
		t.Errorf("slug reads = %d, want 2", reads)
	}
	var memberships int
	if err := fixture.db.NewRaw("SELECT count(*) FROM orgs_memberships WHERE organization_id = ?", created.ID).Scan(context.Background(), &memberships); err != nil {
		t.Fatal(err)
	}
	if memberships != 1 {
		t.Errorf("%d memberships for the organization, want 1: a lost attempt must leave nothing behind", memberships)
	}
	if got := fixture.slugs(t); len(got) != 4 {
		t.Errorf("%d organizations after, want 4 (a lost attempt must leave no row)", len(got))
	}
}

func TestCreateOrganizationStopsWhenTheContextIsCancelled(t *testing.T) {
	fixture := newAllocationFixture(t)
	fixture.seed(t, "org")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := createOrganization(ctx, fixture.db, nowForTest(), createParams{
		Name: "山田", SlugBase: "org", OwnerID: fixture.owner,
	})
	if err == nil {
		t.Fatal("createOrganization on a cancelled context succeeded")
	}
	if got := fixture.slugs(t); len(got) != 1 {
		t.Errorf("%d organizations after a cancelled create, want 1 (the seeded one)", len(got))
	}
}

func TestExplicitSlugConflictIsStillSlugTaken(t *testing.T) {
	fixture := newAllocationFixture(t)
	fixture.seed(t, "acme")
	_, err := createOrganization(context.Background(), fixture.db, nowForTest(), createParams{
		Name: "Acme", Slug: "acme", OwnerID: fixture.owner,
	})
	if err != ErrSlugTaken {
		t.Fatalf("explicit taken slug: %v, want ErrSlugTaken", err)
	}
	_, err = createOrganization(context.Background(), fixture.db, nowForTest(), createParams{
		Name: "Acme", Slug: "Not Valid", OwnerID: fixture.owner,
	})
	if err != ErrInvalidSlug {
		t.Fatalf("explicit invalid slug: %v, want ErrInvalidSlug", err)
	}
}
