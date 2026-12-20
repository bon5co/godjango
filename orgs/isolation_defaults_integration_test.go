//go:build integration

package orgs_test

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/uptrace/bun"
)

// S3f on PostgreSQL: every transaction the store opens is READ COMMITTED
// whatever default_transaction_isolation the database has, and the locked
// read-then-write paths therefore hold under REPEATABLE READ and SERIALIZABLE
// defaults. The reviewer's F3 covers two owners demoting each other; these
// cover the other transactions of the package.

var strictIsolations = []string{"repeatable read", "serializable"}

func TestStoreTransactionsAreReadCommittedWhateverTheDefault(t *testing.T) {
	for _, level := range defaultIsolations {
		t.Run(isolationName(level), func(t *testing.T) {
			withDefaultIsolation(t, level)
			env := orgstest.New(t, orgstest.Postgres())
			requireDefaultIsolation(t, env, level)
			var inside string
			err := env.Store.RunInTx(context.Background(), func(ctx context.Context, tx bun.IDB) error {
				return tx.NewRaw("SHOW transaction_isolation").Scan(ctx, &inside)
			})
			if err != nil {
				t.Fatal(err)
			}
			if inside != "read committed" {
				t.Errorf("Store.RunInTx runs at %q, want read committed", inside)
			}
			// A savepoint inside it inherits that.
			err = env.Store.RunInTx(context.Background(), func(ctx context.Context, tx bun.IDB) error {
				return tx.(bun.Tx).RunInTx(ctx, nil, func(ctx context.Context, sp bun.Tx) error {
					return sp.NewRaw("SHOW transaction_isolation").Scan(ctx, &inside)
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			if inside != "read committed" {
				t.Errorf("a savepoint in Store.RunInTx runs at %q, want read committed", inside)
			}
		})
	}
}

func TestLockedWritesHoldUnderAStrictDefaultOnPostgres(t *testing.T) {
	for _, level := range strictIsolations {
		t.Run(isolationName(level), func(t *testing.T) {
			t.Run("invitations for one email created at once leave one pending", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				requireDefaultIsolation(t, env, level)
				olga := env.NewUser("olga")
				acme := env.CreateOrganization(olga, "Acme", "acme")
				const creators = 12
				clients := make([]*orgstest.Client, creators)
				for i := range clients {
					clients[i] = env.LoginAs(olga)
					clients[i].CSRFToken()
				}
				counts := burst(creators, func(i int) int {
					return clients[i].PostForm("/o/acme/invitations/", url.Values{"email": {"Ana@example.com"}, "role": {"member"}}).Status
				})
				if counts[http.StatusCreated] != creators {
					t.Errorf("statuses %v, want all %d to be 201", counts, creators)
				}
				pending, err := env.Store.PendingInvitations(context.Background(), acme.ID, time.Now().UTC())
				if err != nil {
					t.Fatal(err)
				}
				if len(pending) != 1 {
					t.Errorf("%d pending invitations for one email, want 1", len(pending))
				}
			})

			t.Run("two accepts of one token make one membership", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				olga, carol, dave := env.NewUser("olga"), env.NewUser("carol"), env.NewUser("dave")
				env.CreateOrganization(olga, "Acme", "acme")
				owner := env.LoginAs(olga)
				owner.CSRFToken()
				if page := owner.PostForm("/o/acme/invitations/", url.Values{"email": {"c@example.com"}, "role": {"member"}}); page.Status != http.StatusCreated {
					t.Fatalf("invite = %d", page.Status)
				}
				messages := env.Invitations()
				link := messages[len(messages)-1].URL
				joiners := []*orgstest.Client{env.LoginAs(carol), env.LoginAs(dave)}
				for _, joiner := range joiners {
					joiner.CSRFToken()
				}
				statuses := make([]int, 2)
				invitationsRelease(
					func() { statuses[0] = joiners[0].PostForm(link, url.Values{}).Status },
					func() { statuses[1] = joiners[1].PostForm(link, url.Values{}).Status },
				)
				sort.Ints(statuses)
				if statuses[0] != http.StatusSeeOther || statuses[1] != http.StatusNotFound {
					t.Errorf("accept statuses %v, want one 303 and one 404", statuses)
				}
			})

			t.Run("two owners deleting at once: one deletes, one finds it gone", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				olga, carl := env.NewUser("olga"), env.NewUser("carl")
				acme := env.CreateOrganization(olga, "Acme", "acme")
				env.AddMember(acme, carl, orgs.RoleOwner)
				clients := []*orgstest.Client{env.LoginAs(olga), env.LoginAs(carl)}
				for _, client := range clients {
					client.CSRFToken()
				}
				statuses := make([]int, 2)
				invitationsRelease(
					func() { statuses[0] = clients[0].PostForm("/o/acme/delete/", url.Values{"confirm": {"acme"}}).Status },
					func() { statuses[1] = clients[1].PostForm("/o/acme/delete/", url.Values{"confirm": {"acme"}}).Status },
				)
				sort.Ints(statuses)
				if statuses[0] != http.StatusSeeOther || statuses[1] != http.StatusNotFound {
					t.Errorf("delete statuses %v, want one 303 and one 404", statuses)
				}
			})

			t.Run("two owners leaving at once keep one owner", func(t *testing.T) {
				withDefaultIsolation(t, level)
				env := orgstest.New(t, orgstest.Postgres())
				olga, carl := env.NewUser("olga"), env.NewUser("carl")
				zeroOwners := 0
				const rounds = 15
				for round := 0; round < rounds; round++ {
					acme := env.CreateOrganization(olga, "Round", "")
					env.AddMember(acme, carl, orgs.RoleOwner)
					clients := []*orgstest.Client{env.LoginAs(olga), env.LoginAs(carl)}
					for _, client := range clients {
						client.CSRFToken()
					}
					statuses := make([]int, 2)
					invitationsRelease(
						func() { statuses[0] = clients[0].PostForm("/o/"+acme.Slug+"/leave/", url.Values{}).Status },
						func() { statuses[1] = clients[1].PostForm("/o/"+acme.Slug+"/leave/", url.Values{}).Status },
					)
					sort.Ints(statuses)
					if statuses[0] != http.StatusSeeOther || statuses[1] != http.StatusUnprocessableEntity {
						t.Errorf("round %d: leave statuses %v, want one 303 and one 422", round, statuses)
					}
					owners, err := env.Store.CountOwners(context.Background(), acme.ID)
					if err != nil {
						t.Fatal(err)
					}
					if owners == 0 {
						zeroOwners++
					}
				}
				if zeroOwners > 0 {
					t.Errorf("%d of %d organizations ended with zero owners", zeroOwners, rounds)
				}
			})
		})
	}
}
