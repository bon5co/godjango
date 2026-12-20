package orgs_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// Concurrency of invitations: two accepts of one token at the same moment make
// one membership, two invitations for one email at the same moment leave one
// pending, and an invitation racing the accept of the link it replaces fails
// no request. These run on SQLite, where the pool serialises, and on
// PostgreSQL in the integration-tagged file, where they are a real race.

// invitationsRelease runs every function on its own goroutine, released
// together once all are ready, and waits for them.
func invitationsRelease(jobs ...func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for _, job := range jobs {
		ready.Add(1)
		done.Add(1)
		go func(job func()) {
			defer done.Done()
			ready.Done()
			<-start
			job()
		}(job)
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func invitationsConcurrentContract(t *testing.T, base []orgstest.Option) {
	acceptPage := func(client *orgstest.Client, token, csrf string) *orgstest.Page {
		return client.PostForm("/invitations/"+token+"/", url.Values{"csrf_token": {csrf}})
	}

	t.Run("one user posting the accept twice at once", func(t *testing.T) {
		fixture := invitationsSetup(t, base, false)
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		bob := fixture.env.NewUser("bob")
		clients := []*orgstest.Client{fixture.env.LoginAs(bob), fixture.env.LoginAs(bob)}
		csrf := []string{clients[0].CSRFToken(), clients[1].CSRFToken()}
		pages := make([]*orgstest.Page, 2)
		invitationsRelease(
			func() { pages[0] = acceptPage(clients[0], token, csrf[0]) },
			func() { pages[1] = acceptPage(clients[1], token, csrf[1]) },
		)
		invitationsExpectOneWinner(t, pages)
		count := 0
		for username := range fixture.roles(t) {
			if username == "bob" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("bob has %d memberships, want 1", count)
		}
	})

	t.Run("two users posting the accept at once", func(t *testing.T) {
		fixture := invitationsSetup(t, base, false)
		token := fixture.token(t, "ana@example.com", orgs.RoleAdmin)
		bob, carol := fixture.env.NewUser("bob"), fixture.env.NewUser("carol")
		clients := []*orgstest.Client{fixture.env.LoginAs(bob), fixture.env.LoginAs(carol)}
		csrf := []string{clients[0].CSRFToken(), clients[1].CSRFToken()}
		pages := make([]*orgstest.Page, 2)
		invitationsRelease(
			func() { pages[0] = acceptPage(clients[0], token, csrf[0]) },
			func() { pages[1] = acceptPage(clients[1], token, csrf[1]) },
		)
		winner := invitationsExpectOneWinner(t, pages)
		roles := fixture.roles(t)
		_, bobIn := roles["bob"]
		_, carolIn := roles["carol"]
		if bobIn == carolIn {
			t.Errorf("bob member %v, carol member %v: exactly one of them must have joined", bobIn, carolIn)
		}
		row := fixture.rowByHash(t, token)
		accepter := []*orgstest.User{bob, carol}[winner]
		if row.AcceptedByID == nil || *row.AcceptedByID != accepter.ID {
			t.Errorf("accepted_by_id = %v, want the winner %s", row.AcceptedByID, accepter.ID)
		}
	})

	t.Run("many accepts through the store", func(t *testing.T) {
		fixture := invitationsSetup(t, base, false)
		store := fixture.env.Store
		token := fixture.token(t, "ana@example.com", orgs.RoleMember)
		const attempts = 12
		users := make([]*orgstest.User, attempts)
		for index := range users {
			users[index] = fixture.env.NewUser("racer" + strings.Repeat("x", index))
		}
		results := make([]error, attempts)
		jobs := make([]func(), attempts)
		for index := range jobs {
			index := index
			jobs[index] = func() {
				_, results[index] = store.AcceptInvitation(context.Background(), token, users[index].ID, fixture.clock.Now())
			}
		}
		invitationsRelease(jobs...)
		wins := 0
		for index, err := range results {
			switch {
			case err == nil:
				wins++
			case !errors.Is(err, orgs.ErrNotFound):
				t.Errorf("attempt %d failed with %v, want ErrNotFound", index, err)
			}
		}
		if wins != 1 {
			t.Errorf("%d accepts succeeded, want exactly 1", wins)
		}
		joined := 0
		for username := range fixture.roles(t) {
			if strings.HasPrefix(username, "racer") {
				joined++
			}
		}
		if joined != 1 {
			t.Errorf("%d racers joined, want 1", joined)
		}

		// The same user, many times: one membership, one win.
		again := fixture.token(t, "bea@example.com", orgs.RoleMember)
		same := fixture.env.NewUser("same")
		results = make([]error, attempts)
		for index := range jobs {
			index := index
			jobs[index] = func() {
				_, results[index] = store.AcceptInvitation(context.Background(), again, same.ID, fixture.clock.Now())
			}
		}
		invitationsRelease(jobs...)
		wins = 0
		for _, err := range results {
			if err == nil {
				wins++
			}
		}
		if _, member := fixture.roles(t)["same"]; wins != 1 || !member {
			t.Errorf("same user: %d wins, member %v, want 1 and true", wins, member)
		}
	})

	t.Run("invitations for one email created at once leave one pending", func(t *testing.T) {
		fixture := invitationsSetup(t, base, false)
		const attempts = 6
		clients := make([]*orgstest.Client, attempts)
		csrf := make([]string, attempts)
		for index := range clients {
			clients[index] = fixture.env.LoginAs(fixture.owner)
			csrf[index] = clients[index].CSRFToken()
		}
		statuses := make([]int, attempts)
		jobs := make([]func(), attempts)
		for index := range jobs {
			index := index
			jobs[index] = func() {
				page := clients[index].PostForm(invitationsPath, url.Values{
					"email": {"ana@example.com"}, "role": {"member"}, "csrf_token": {csrf[index]},
				})
				statuses[index] = page.Status
			}
		}
		invitationsRelease(jobs...)
		for index, status := range statuses {
			if status != http.StatusCreated {
				t.Errorf("create %d = %d, want 201", index, status)
			}
		}
		pending, revoked := 0, 0
		for _, row := range fixture.rows(t) {
			if row.RevokedAt == nil && row.AcceptedAt == nil {
				pending++
			} else {
				revoked++
			}
		}
		if pending != 1 || revoked != attempts-1 {
			t.Errorf("%d pending and %d revoked, want 1 and %d", pending, revoked, attempts-1)
		}
	})

	t.Run("a new invitation racing the accept of the one it replaces", func(t *testing.T) {
		for round := 0; round < 8; round++ {
			fixture := invitationsSetup(t, base, false)
			old := fixture.token(t, "ana@example.com", orgs.RoleMember)
			owner := fixture.env.LoginAs(fixture.owner)
			bob := fixture.env.LoginAs(fixture.env.NewUser("bob"))
			ownerCSRF, bobCSRF := owner.CSRFToken(), bob.CSRFToken()
			var created, accepted *orgstest.Page
			invitationsRelease(
				func() {
					created = owner.PostForm(invitationsPath, url.Values{
						"email": {"ANA@example.com"}, "role": {"member"}, "csrf_token": {ownerCSRF},
					})
				},
				func() { accepted = acceptPage(bob, old, bobCSRF) },
			)
			if created.Status != http.StatusCreated {
				t.Fatalf("round %d: create = %d %s", round, created.Status, created.Body)
			}
			if accepted.Status != http.StatusSeeOther && accepted.Status != http.StatusNotFound {
				t.Fatalf("round %d: accept = %d %s", round, accepted.Status, accepted.Body)
			}
			row := fixture.rowByHash(t, old)
			if row.AcceptedAt != nil && row.RevokedAt != nil {
				t.Errorf("round %d: the old invitation is both accepted and revoked: %+v", round, row)
			}
			if (accepted.Status == http.StatusSeeOther) != (row.AcceptedAt != nil) {
				t.Errorf("round %d: accept answered %d but accepted_at = %v", round, accepted.Status, row.AcceptedAt)
			}
		}
	})
}

// invitationsExpectOneWinner checks that exactly one page is the 303 to the
// organization and the rest are the 404 page, and returns the winner's index.
func invitationsExpectOneWinner(t *testing.T, pages []*orgstest.Page) int {
	t.Helper()
	winner := -1
	for index, page := range pages {
		switch page.Status {
		case http.StatusSeeOther:
			if page.Location() != "/o/acme/" {
				t.Errorf("accept %d redirected to %q", index, page.Location())
			}
			if winner != -1 {
				t.Errorf("two accepts succeeded")
			}
			winner = index
		case http.StatusNotFound:
			if !strings.Contains(page.Text(), invitationsGoneText) {
				t.Errorf("accept %d: 404 without the text: %q", index, page.Text())
			}
		default:
			t.Errorf("accept %d = %d %s", index, page.Status, page.Body)
		}
	}
	if winner == -1 {
		t.Fatal("no accept succeeded")
	}
	return winner
}
