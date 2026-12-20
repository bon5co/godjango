// Destination: orgs/F2_slug_scan_cost_test.go, package orgs_test.
//
// Finding F2: UniqueSlug (orgs/slug.go:63-82) probes candidates one query at a
// time from base-2 upward, and createOrganization calls it inside the creating
// transaction (orgs/store.go:278). The k-th organization (or user, via the
// personal-organization hook) whose slug base is already taken costs k-1
// sequential SELECTs before its INSERT. S4a maps every username without an
// ASCII letter or digit to the base "org", so after n such signups the next one
// costs n round trips inside the user-creation transaction.
//
// Run (SQLite, no PostgreSQL needed):
//
//	go test -count=1 -run 'TestF2' -v ./orgs/
package orgs_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/uptrace/bun"
)

type f2Counter struct{ slugProbes atomic.Int64 }

func (counter *f2Counter) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (counter *f2Counter) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if strings.HasPrefix(event.Query, "SELECT count(*) FROM orgs_organizations WHERE slug") {
		counter.slugProbes.Add(1)
	}
}

func TestF2PersonalOrganizationSlugAllocationIsNotLinearInTheNumberOfTakenSuffixes(t *testing.T) {
	env := orgstest.New(t)
	password := "correct horse"
	const existing = 150
	for i := 0; i < existing; i++ {
		// Distinct usernames with no ASCII letter or digit: slug base "org" for all (S4a: "山田" -> org).
		name := string([]rune{rune(0x4e00 + i), rune(0x5e00 + i)})
		if _, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{Username: name, Password: nil}); err != nil {
			t.Fatalf("user %d: %v", i, err)
		}
	}
	_ = password
	counter := &f2Counter{}
	env.DB.Bun().AddQueryHook(counter)
	if _, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{Username: "新規ユーザー"}); err != nil {
		t.Fatal(err)
	}
	probes := counter.slugProbes.Load()
	t.Logf("slug-availability queries issued while creating user %d: %d", existing+1, probes)
	if probes > 10 {
		t.Errorf("creating one more user whose slug base is taken %d times issued %d slug probes inside the user-creation transaction, want a small constant", existing, probes)
	}
}
