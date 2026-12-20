//go:build integration

// Destination: orgs/R2F2_auth_runintx_hook_isolation_test.go, package orgs_test.
//
// Finding R2-F2: the round-1 fix for F3/F1 sets READ COMMITTED only where
// auth.BunStore.InsertUser itself opens the transaction (auth/bun_store.go:114-120).
// auth.BunStore.RunInTx (auth/bun_store.go:366-373) opens its transaction with nil
// options, so every user created through a store it hands out runs the
// personal-organization hook (a read of the taken slugs followed by an insert)
// at the database default. docs/organizations.md ("User-creation seam") says
// "the application chooses that isolation", but RunInTx takes no options and
// is the only constructor of a transaction-bound hooked store, so an
// application cannot choose. the organizations contract (S4a): any number of concurrent creators of
// one slug base all succeed (no 5xx); S3f: the store sets the isolation it
// relies on explicitly. Under a SERIALIZABLE default, concurrent creations
// fail with 40001 and no creation can be retried inside the transaction.
//
// Run:
//
//	export GODJANGO_TEST_DATABASE_URL='postgres://postgres@localhost:5432/postgres?sslmode=disable'
//	go test -count=1 -tags=integration -run 'TestR2F2' -v ./orgs/
package orgs_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestR2F2UsersCreatedInsideAuthRunInTxGetTheirPersonalOrganizationWhateverTheDefaultIsolation(t *testing.T) {
	for _, isolation := range []string{"", "serializable"} {
		name := isolation
		if name == "" {
			name = "server default (control: read committed)"
		}
		t.Run(name, func(t *testing.T) {
			if isolation != "" {
				base := os.Getenv("GODJANGO_TEST_DATABASE_URL")
				separator := "?"
				if strings.Contains(base, "?") {
					separator = "&"
				}
				t.Setenv("GODJANGO_TEST_DATABASE_URL", base+separator+"default_transaction_isolation="+url.QueryEscape(isolation))
			}
			env := orgstest.New(t, orgstest.Postgres())
			const creators = 16
			errs := make([]error, creators)
			var group sync.WaitGroup
			start := make(chan struct{})
			for i := 0; i < creators; i++ {
				group.Add(1)
				go func() {
					defer group.Done()
					<-start
					// An application that creates a user together with its own rows in one
					// transaction. The usernames have no ASCII letter or digit, so every
					// personal organization competes for the slug base "org" (S4a).
					errs[i] = env.AuthStore.RunInTx(context.Background(), func(ctx context.Context, tx *auth.BunStore) error {
						_, err := auth.NewManager(tx, auth.NewPasswordHasher()).CreateUser(ctx, auth.CreateUserOptions{
							Username: string([]rune{rune(0x4e00 + i), rune(0x4e50 + i)}),
							Email:    fmt.Sprintf("u%d@example.com", i),
						})
						return err
					})
				}()
			}
			close(start)
			group.Wait()
			failed := 0
			var first error
			for _, err := range errs {
				if err != nil {
					failed++
					if first == nil {
						first = err
					}
				}
			}
			if failed > 0 {
				t.Errorf("%d of %d concurrent user creations inside auth.BunStore.RunInTx failed (default_transaction_isolation=%q), want none; first error: %v",
					failed, creators, isolation, first)
			}
		})
	}
}
