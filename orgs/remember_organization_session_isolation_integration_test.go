//go:build integration

// Destination: orgs/R2F4_remember_organization_session_write_isolation_test.go, package orgs_test.
//
// Finding R2-F4: orgs.RememberOrganization (orgs/context.go:96-108, called for
// every /o/{slug}/ request from orgs/handlers.go:154) makes an organization
// page view a session WRITE the moment the user's last-used organization
// changes. Before this change a GET of a page did not write the session. The
// session row is saved by scs at the first byte of the response, after the
// handler's work, with one pool-level statement (web/session_store.go:64-75)
// at the database's default isolation. Under REPEATABLE READ or SERIALIZABLE
// that UPDATE fails with 40001 when another request of the same session (a
// second tab, an htmx request fired by the page) commits the session row first,
// and scs answers 500 for a request whose page rendered correctly and whose
// remembered-organization write is best effort by nature. At READ COMMITTED
// the same race is a harmless last-writer-wins.
//
// The competing session commit is held open by hand, so no timing race is needed.
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://calicoagent@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR2F4' -v ./orgs/
package orgs_test

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func r2f4WithDefaultIsolation(t *testing.T, isolation string) {
	t.Helper()
	base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if base == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	if isolation == "" {
		return
	}
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	t.Setenv("GODJANGO_TEST_DATABASE_URL", base+separator+"default_transaction_isolation="+url.QueryEscape(isolation))
}

func TestR2F4OrganizationPageViewDoesNotFailWhenTheSessionRowIsBusy(t *testing.T) {
	for _, isolation := range []string{"", "repeatable read", "serializable"} {
		name := isolation
		if name == "" {
			name = "server default (control: read committed)"
		}
		t.Run(name, func(t *testing.T) {
			r2f4WithDefaultIsolation(t, isolation)
			ctx := context.Background()
			env := orgstest.New(t, orgstest.Postgres())
			olga := env.NewUser("olga")
			env.CreateOrganization(olga, "Acme", "acme")
			client := env.LoginAs(olga)
			// Settle the session with a page of another organization first, so
			// that visiting acme changes the remembered organization.
			if page := client.Get("/o/olga/"); page.Status != http.StatusOK {
				t.Fatalf("first page view: %d", page.Status)
			}

			competing, err := env.DB.Bun().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer competing.Rollback()
			// Another request of the same session saving it, not yet committed.
			if _, err := competing.ExecContext(ctx, "UPDATE auth_sessions SET expires_at = expires_at"); err != nil {
				t.Fatal(err)
			}
			status := make(chan int, 1)
			go func() { status <- client.Get("/o/acme/").Status }()
			deadline := time.Now().Add(10 * time.Second)
			for {
				var waiting int
				if err := env.DB.Bun().NewRaw(
					"SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'",
				).Scan(ctx, &waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the page view never waited for the session row: it did not write the session")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := competing.Commit(); err != nil {
				t.Fatal(err)
			}
			if got := <-status; got != http.StatusOK {
				t.Errorf("organization page answered %d when another request of the session committed the session row first, want 200 (default_transaction_isolation=%q)", got, isolation)
			}
		})
	}
}
