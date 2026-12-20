package orgs_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/uptrace/bun"
)

// S4a: allocating a slug costs the same number of queries however many
// suffixes of its base are taken. This counts every SELECT on
// orgs_organizations, not only the old per-candidate probe, so a replacement
// that probes in another shape is caught too.

type organizationSelects struct{ count atomic.Int64 }

func (counter *organizationSelects) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (counter *organizationSelects) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if strings.HasPrefix(event.Query, "SELECT") && strings.Contains(event.Query, "orgs_organizations") {
		counter.count.Add(1)
	}
}

func TestPersonalOrganizationSlugCostIsTheSameAtEverySize(t *testing.T) {
	env := orgstest.New(t)
	counter := &organizationSelects{}
	env.DB.Bun().AddQueryHook(counter)
	cjk := func(i int) string { return string([]rune{rune(0x4e00 + i), rune(0x5e00 + i)}) } // slug base "org"
	measured := map[int]int64{}
	created := 0
	for _, size := range []int{1, 20, 150} {
		for ; created < size-1; created++ {
			if _, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{Username: cjk(created)}); err != nil {
				t.Fatal(err)
			}
		}
		before := counter.count.Load()
		if _, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{Username: cjk(created)}); err != nil {
			t.Fatal(err)
		}
		created++
		measured[size] = counter.count.Load() - before
	}
	for size, selects := range measured {
		if selects != 1 {
			t.Errorf("creating user %d (slug base org taken %d times) issued %d selects on orgs_organizations, want 1: %v", size, size-1, selects, measured)
		}
	}
	var slugs int
	if err := env.DB.Bun().NewRaw("SELECT count(DISTINCT slug) FROM orgs_organizations WHERE slug = 'org' OR slug LIKE 'org-%'").Scan(context.Background(), &slugs); err != nil {
		t.Fatal(err)
	}
	if slugs != 150 {
		t.Errorf("%d distinct org slugs after 150 users, want 150", slugs)
	}
}

func TestOrganizationCreateSlugCostIsTheSameAtEverySize(t *testing.T) {
	env := orgstest.New(t)
	owner := env.NewUser("owner")
	counter := &organizationSelects{}
	env.DB.Bun().AddQueryHook(counter)
	measured := map[int]int64{}
	created := 0
	for _, size := range []int{1, 10, 100} {
		for ; created < size-1; created++ {
			env.CreateOrganization(owner, "Acme", "")
		}
		before := counter.count.Load()
		organization := env.CreateOrganization(owner, "Acme", "")
		created++
		measured[size] = counter.count.Load() - before
		want := "acme"
		if size > 1 {
			want = fmt.Sprintf("acme-%d", size)
		}
		if organization.Slug != want {
			t.Errorf("organization %d has slug %q, want the lowest free %q", size, organization.Slug, want)
		}
	}
	for size, selects := range measured {
		if selects != 1 {
			t.Errorf("creating organization %d issued %d selects on orgs_organizations, want 1: %v", size, selects, measured)
		}
	}
}
