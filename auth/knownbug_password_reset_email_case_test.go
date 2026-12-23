//go:build sqlite_integration

package auth_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

// Source: Django's PasswordResetForm.get_users matches email__iexact. The
// reset view answers "instructions were sent" either way, so the user who types
// their address in lower case just never gets the mail.
func TestIssue54EmailLookupIgnoresCaseLikeDjango(t *testing.T) {
	knownbug.Expect(t, 54, "found 0 users, want 1")
	ctx := context.Background()
	db := testdb.SQLite(t, auth.App)
	manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
	if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "jane", Email: "Jane.Doe@example.com"}); err != nil {
		t.Fatal(err)
	}
	users, err := manager.UsersByEmail(ctx, "jane.doe@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Errorf("UsersByEmail(lower case) found %d users, want 1", len(users))
	}
}
