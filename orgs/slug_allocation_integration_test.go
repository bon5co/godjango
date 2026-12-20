//go:build integration

package orgs_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

// S4a and S3f on PostgreSQL: bursts of creators of one slug base all succeed
// and take exactly the lowest free suffixes, whether the database defaults to
// READ COMMITTED or to a stricter level. The signup path runs the allocation
// inside the auth store's transaction, which this package does not open, so
// it is the one the default isolation reaches.

// withDefaultIsolation makes the test database's connections default to the
// given transaction isolation, by the connection string (default is the
// server's, READ COMMITTED here). The parameter is replaced, never appended: a
// connection string that already carries one (a run under a strict ambient
// default) would otherwise keep its own and the test would not run at level.
func withDefaultIsolation(t *testing.T, level string) {
	t.Helper()
	base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Del("default_transaction_isolation")
	if level != "" {
		query.Set("default_transaction_isolation", level)
	}
	parsed.RawQuery = query.Encode()
	t.Setenv("GODJANGO_TEST_DATABASE_URL", parsed.String())
}

// defaultIsolations are the database defaults every PostgreSQL test of S3f
// runs under: the server default and the two stricter levels.
var defaultIsolations = []string{"", "repeatable read", "serializable"}

// hookIsolations are the defaults the personal-organization hook is tested
// under. It runs in the auth store's user-creation transaction, which opens
// READ COMMITTED on PostgreSQL whatever the default is, so it is the same three.
var hookIsolations = defaultIsolations

func isolationName(level string) string {
	if level == "" {
		return "server default"
	}
	return level
}

// requireDefaultIsolation fails unless the pool's connections really default
// to level, so a test under a stricter default cannot pass because the setting
// never reached the database.
func requireDefaultIsolation(t *testing.T, env *orgstest.Env, level string) {
	t.Helper()
	var got string
	if err := env.DB.Bun().NewRaw("SHOW default_transaction_isolation").Scan(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	want := level
	if want == "" {
		want = "read committed"
	}
	if got != want {
		t.Fatalf("default_transaction_isolation = %q, want %q: the test setup did not reach the database", got, want)
	}
}

// burst runs call(0..n-1) concurrently, released together, and returns how
// many of each status came back.
func burst(n int, call func(i int) int) map[int]int {
	statuses := make([]int, n)
	jobs := make([]func(), n)
	for i := range jobs {
		jobs[i] = func() { statuses[i] = call(i) }
	}
	invitationsRelease(jobs...)
	counts := map[int]int{}
	for _, status := range statuses {
		counts[status]++
	}
	return counts
}

// expectLowestSuffixes asserts the organizations whose slug is base or
// base-N are exactly base, base-2, ..., base-n: every creator got a distinct
// slug and none was skipped.
func expectLowestSuffixes(t *testing.T, env *orgstest.Env, base string, n int) {
	t.Helper()
	var slugs []string
	if err := env.DB.Bun().NewRaw(
		"SELECT slug FROM orgs_organizations WHERE slug = ? OR slug LIKE ?", base, base+"-%",
	).Scan(context.Background(), &slugs); err != nil {
		t.Fatal(err)
	}
	have := map[string]int{}
	for _, slug := range slugs {
		have[slug]++
	}
	for i := 1; i <= n; i++ {
		candidate := base
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d", base, i)
		}
		if have[candidate] != 1 {
			t.Errorf("slug %q taken %d times, want once (of %d creators)", candidate, have[candidate], n)
		}
		delete(have, candidate)
	}
	for extra, count := range have {
		t.Errorf("unexpected slug %q (%d)", extra, count)
	}
}

func signupValues(i int) (username string, values url.Values) {
	username = string([]rune{rune(0x4e00 + i), rune(0x4e50 + i)}) // distinct CJK, slug base org
	return username, url.Values{
		"username": {username}, "email": {fmt.Sprintf("u%d@example.com", i)},
		"password1": {"correct horse"}, "password2": {"correct horse"},
	}
}

func TestSlugAllocationBurstOfOrganizationsOnPostgres(t *testing.T) {
	const creators = 60 // three times the retry cap this replaced
	for _, level := range defaultIsolations {
		t.Run(isolationName(level), func(t *testing.T) {
			withDefaultIsolation(t, level)
			env := orgstest.New(t, orgstest.Postgres())
			requireDefaultIsolation(t, env, level)
			clients := make([]*orgstest.Client, creators)
			for i := range clients {
				clients[i] = env.LoginAs(env.NewUser(fmt.Sprintf("creator%d", i)))
				clients[i].CSRFToken()
			}
			counts := burst(creators, func(i int) int {
				return clients[i].PostForm("/orgs/new/", url.Values{"name": {"Acme"}}).Status
			})
			if counts[http.StatusSeeOther] != creators {
				t.Errorf("statuses %v, want all %d to be 303", counts, creators)
			}
			expectLowestSuffixes(t, env, "acme", creators)
		})
	}
}

func TestSlugAllocationBurstOfSignupsOnPostgres(t *testing.T) {
	const creators = 60
	for _, level := range hookIsolations {
		t.Run(isolationName(level), func(t *testing.T) {
			t.Run("signups with non-Latin usernames", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				requireDefaultIsolation(t, env, level)
				anonymous := make([]*orgstest.Client, creators)
				for i := range anonymous {
					anonymous[i] = env.Anonymous()
					anonymous[i].CSRFToken()
				}
				counts := burst(creators, func(i int) int {
					_, values := signupValues(i)
					return anonymous[i].PostForm("/accounts/signup/", values).Status
				})
				if counts[http.StatusSeeOther] != creators {
					t.Errorf("statuses %v, want all %d to be 303", counts, creators)
				}
				var orphans int
				if err := env.DB.Bun().NewRaw(`SELECT count(*) FROM auth_users u
					WHERE NOT EXISTS (SELECT 1 FROM orgs_organizations o WHERE o.personal_user_id = u.id)`,
				).Scan(context.Background(), &orphans); err != nil {
					t.Fatal(err)
				}
				if orphans != 0 {
					t.Errorf("%d users without a personal organization", orphans)
				}
				expectLowestSuffixes(t, env, "org", creators)
			})

			t.Run("signups and created organizations competing for one base", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				requireDefaultIsolation(t, env, level)
				half := creators / 2
				anonymous := make([]*orgstest.Client, half)
				makers := make([]*orgstest.Client, half)
				for i := 0; i < half; i++ {
					anonymous[i] = env.Anonymous()
					anonymous[i].CSRFToken()
					makers[i] = env.LoginAs(env.NewUser(fmt.Sprintf("maker%d", i)))
					makers[i].CSRFToken()
				}
				// The makers' own personal organizations take the bases maker0,
				// maker1, ...; only "org" is contended here.
				counts := burst(2*half, func(i int) int {
					if i%2 == 0 {
						_, values := signupValues(i / 2)
						return anonymous[i/2].PostForm("/accounts/signup/", values).Status
					}
					return makers[i/2].PostForm("/orgs/new/", url.Values{"name": {"Org"}}).Status
				})
				if counts[http.StatusSeeOther] != 2*half {
					t.Errorf("statuses %v, want all %d to be 303", counts, 2*half)
				}
				expectLowestSuffixes(t, env, "org", 2*half)
			})
		})
	}
}

// A given slug that loses a race to another creator is still the 422 of S4b,
// never a 5xx and never silently another slug.
func TestExplicitSlugRaceIsStill422OnPostgres(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	const creators = 12
	clients := make([]*orgstest.Client, creators)
	for i := range clients {
		clients[i] = env.LoginAs(env.NewUser(fmt.Sprintf("racer%d", i)))
		clients[i].CSRFToken()
	}
	counts := burst(creators, func(i int) int {
		return clients[i].PostForm("/orgs/new/", url.Values{"name": {"Same"}, "slug": {"same"}}).Status
	})
	if counts[http.StatusSeeOther] != 1 || counts[http.StatusUnprocessableEntity] != creators-1 {
		t.Errorf("statuses %v, want one 303 and %d 422", counts, creators-1)
	}
}
