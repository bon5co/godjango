//go:build integration

// Destination: orgs/F3_isolation_level_test.go, package orgs_test.
//
// Finding F3: Store.membersLocked (orgs/store_members.go:131-188) and
// Store.CreateInvitation (orgs/store_invitations.go:80-121) take the
// organization row lock and then read the owner count / pending invitations
// with plain SELECTs, which is only correct when every statement takes a fresh
// snapshot (READ COMMITTED; the comment at store_members.go:152-155 says so).
// Store.RunInTx passes nil TxOptions (orgs/store.go:45-49), so the transaction
// inherits the database's default_transaction_isolation. On a PostgreSQL whose
// default is REPEATABLE READ (set in the connection string, or ALTER DATABASE /
// ALTER ROLE ... SET default_transaction_isolation), the snapshot is taken
// before the lock wait, the second decision runs on a stale owner count, and S3d
// ("an organization always keeps at least one owner") is broken.
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestF3' -v ./orgs/
package orgs_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestF3LastOwnerSurvivesWhenTheDatabaseDefaultsToRepeatableRead(t *testing.T) {
	base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	t.Setenv("GODJANGO_TEST_DATABASE_URL", base+separator+"default_transaction_isolation=repeatable%20read")

	env := orgstest.New(t, orgstest.Postgres())
	olga, carl := env.NewUser("olga"), env.NewUser("carl")
	zeroOwners := 0
	const rounds = 20
	for round := 0; round < rounds; round++ {
		organization := env.CreateOrganization(olga, "Round", "")
		env.AddMember(organization, carl, orgs.RoleOwner)
		clients := map[string]*orgstest.Client{"olga": env.LoginAs(olga), "carl": env.LoginAs(carl)}
		for _, client := range clients {
			client.CSRFToken()
		}
		var group sync.WaitGroup
		start := make(chan struct{})
		call := func(actor, target string, targetUser *orgstest.User) {
			defer group.Done()
			<-start
			clients[actor].PostForm(
				"/o/"+organization.Slug+"/members/"+targetUser.ID+"/role/",
				url.Values{"role": {"admin"}},
			)
		}
		group.Add(2)
		go call("olga", "carl", carl) // each of two owners demotes the other
		go call("carl", "olga", olga)
		close(start)
		group.Wait()
		owners, err := env.Store.CountOwners(context.Background(), organization.ID)
		if err != nil {
			t.Fatal(err)
		}
		if owners == 0 {
			zeroOwners++
		}
	}
	if zeroOwners > 0 {
		t.Errorf("%d of %d organizations ended with zero owners after two owners demoted each other at once (S3d: an organization always keeps at least one owner)", zeroOwners, rounds)
	}
}
