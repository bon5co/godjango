package auth_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// Sign-up has stored such an address with the plain letter. Who types it as at
// sign-up is either found, or told by the upgrade notes.
func TestAnAccountStoredWithADomainOfTheEarlierRuleIsFoundOrNamedInTheNotes(t *testing.T) {
	notes, err := os.ReadFile("../docs/upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	named := strings.Contains(string(notes), "\u0130") || strings.Contains(string(notes), "U+0130")
	sessEachDatabase(t, func(t *testing.T, _ *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		manager := auth.NewManager(store, auth.NewPasswordHasher())
		for username, typed := range map[string]string{
			// A Turkish keyboard with caps lock on writes "i" as U+0130.
			"ana":   "ana@\u0130NFO.example",
			"kemal": "kemal@\u212aIOSK.example",
		} {
			// The domain through strings.ToLower is what sign-up stored.
			local, domain, _ := strings.Cut(typed, "@")
			stored := local + "@" + strings.ToLower(domain)
			if err := store.InsertUser(ctx, &auth.User{
				Username: username, Email: stored, PasswordHash: "!", IsActive: true, DateJoined: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
			users, err := manager.UsersByEmail(ctx, typed)
			if err != nil {
				t.Fatal(err)
			}
			if len(users) == 0 && !named {
				t.Errorf("UsersByEmail(%q) finds nobody, the account signed up with it is stored as %q, and docs/upgrading.md does not say so", typed, stored)
			}
		}
	})
}
