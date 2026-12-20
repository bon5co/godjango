//go:build integration

// Destination: orgs/F4_accept_vs_delete_test.go, package orgs_test.
//
// Candidate finding F4: AcceptInvitation (orgs/store_invitations.go:243-281)
// locks the invitation row (UPDATE claim) and then inserts a membership, which
// takes a key-share lock on the organization row; DeleteOrganization
// (orgs/store_lifecycle.go:26-46) deletes the organization row and cascades to
// the invitation row. Opposite lock order, so concurrent accept and delete can
// deadlock (PostgreSQL aborts one with 40P01, surfaced as 500) or violate the
// membership foreign key. Expected: both succeed, or the accept answers 404
// (the invitation went with the organization). Never 5xx.
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=3 -tags=integration -run 'TestF4' -v ./orgs/
package orgs_test

import (
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestF4AcceptRacingDeleteNeverAnswers5xx(t *testing.T) {
	env := orgstest.New(t, orgstest.Postgres())
	olga, carol := env.NewUser("olga"), env.NewUser("carol")
	owner, joiner := env.LoginAs(olga), env.LoginAs(carol)
	owner.CSRFToken()
	joiner.CSRFToken()
	const rounds = 30
	bad := 0
	for round := 0; round < rounds; round++ {
		slug := fmt.Sprintf("race-%d", round)
		env.CreateOrganization(olga, "Race", slug)
		if page := owner.PostForm("/o/"+slug+"/invitations/", url.Values{"email": {"c@example.com"}, "role": {"member"}}); page.Status != http.StatusCreated {
			t.Fatalf("invite = %d", page.Status)
		}
		messages := env.Invitations()
		link := messages[len(messages)-1].URL
		var group sync.WaitGroup
		start := make(chan struct{})
		var accept, remove *orgstest.Page
		group.Add(2)
		go func() { defer group.Done(); <-start; accept = joiner.PostForm(link, url.Values{}) }()
		go func() {
			defer group.Done()
			<-start
			remove = owner.PostForm("/o/"+slug+"/delete/", url.Values{"confirm": {slug}})
		}()
		close(start)
		group.Wait()
		if accept.Status >= 500 || remove.Status >= 500 {
			bad++
			t.Logf("round %d: accept=%d delete=%d", round, accept.Status, remove.Status)
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d rounds answered 5xx when an accept raced the deletion of its organization", bad, rounds)
	}
}
