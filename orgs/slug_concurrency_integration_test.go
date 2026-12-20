//go:build integration

// Destination: orgs/F1_slug_retry_cap_test.go, package orgs_test.
//
// Finding F1: createOrganization (orgs/store.go:255-307) gives up after 20
// slug attempts, and a loser of a slug race re-derives the SAME next candidate
// as every other loser, so exactly one contender wins per round. With more than
// 20 concurrent creators of one slug base, the 21st and later all fail with
// "godjango orgs: could not find a free slug". That error aborts
// POST /orgs/new/ (500) and, through PersonalOrganizationHook, aborts user
// creation (signup answers 500). S4a defines "org" as the slug of every
// non-Latin username, so a burst of such signups is the natural trigger.
//
// Run (PostgreSQL only; SQLite serialises writers and passes):
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestF1' -v ./orgs/
package orgs_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

const f1Contenders = 40 // well above the cap of 20 attempts

func f1Burst(n int, call func(i int) int) map[int]int {
	statuses := make([]int, n)
	var group sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			statuses[i] = call(i)
		}()
	}
	close(start)
	group.Wait()
	counts := map[int]int{}
	for _, status := range statuses {
		counts[status]++
	}
	return counts
}

// Entry point 1: POST /orgs/new/ with no slug, same name, many creators.
func TestF1ConcurrentOrganizationCreateWithDerivedSlug(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	clients := make([]*orgstest.Client, f1Contenders)
	for i := range clients {
		clients[i] = env.LoginAs(env.NewUser(fmt.Sprintf("creator%d", i)))
		clients[i].CSRFToken()
	}
	counts := f1Burst(f1Contenders, func(i int) int {
		return clients[i].PostForm("/orgs/new/", url.Values{"name": {"Acme"}}).Status
	})
	if counts[http.StatusSeeOther] != f1Contenders {
		t.Errorf("%d concurrent creations of an organization named Acme: statuses %v, want all %d to be 303",
			f1Contenders, counts, f1Contenders)
	}
	var slugs []string
	if err := env.DB.Bun().NewRaw(
		"SELECT slug FROM orgs_organizations WHERE name = 'Acme'",
	).Scan(context.Background(), &slugs); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, slug := range slugs {
		if !orgs.ValidSlug(slug) || seen[slug] {
			t.Errorf("slug %q is invalid or duplicated", slug)
		}
		seen[slug] = true
	}
}

// Entry point 2: POST /accounts/signup/ with distinct non-Latin usernames. S4a
// derives the slug "org" for every one of them, so each personal organization
// competes for the same slug sequence (org, org-2, org-3, ...).
func TestF1ConcurrentSignupsWithNonLatinUsernamesAllGetAPersonalOrganization(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	anonymous := make([]*orgstest.Client, f1Contenders)
	for i := range anonymous {
		anonymous[i] = env.Anonymous()
		anonymous[i].CSRFToken()
	}
	counts := f1Burst(f1Contenders, func(i int) int {
		name := string([]rune{rune(0x4e00 + i), rune(0x4e50 + i)}) // distinct CJK usernames, slug base "org"
		return anonymous[i].PostForm("/accounts/signup/", url.Values{
			"username": {name}, "email": {fmt.Sprintf("u%d@example.com", i)},
			"password1": {"correct horse"}, "password2": {"correct horse"},
		}).Status
	})
	if counts[http.StatusSeeOther] != f1Contenders {
		t.Errorf("%d concurrent signups with distinct non-Latin usernames: statuses %v, want all %d to be 303",
			f1Contenders, counts, f1Contenders)
	}
	// Whatever the statuses, the invariant "every user has a personal
	// organization" must hold: a failed signup leaves no user behind (S10a).
	var orphans int
	if err := env.DB.Bun().NewRaw(`SELECT count(*) FROM auth_users u
		WHERE NOT EXISTS (SELECT 1 FROM orgs_organizations o WHERE o.personal_user_id = u.id)`,
	).Scan(context.Background(), &orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Errorf("%d users have no personal organization", orphans)
	}
}

var _ = auth.App
