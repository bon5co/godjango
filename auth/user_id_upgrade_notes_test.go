package auth_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// auth_users.id is free text on SQLite and InsertUser keeps the id it is given,
// so a project can hold users like this one. UserByID finds no such user, so
// they sign in and are signed out again on the next request: the upgrade notes
// have to say so.
func TestUpgradeNotesSayThatAUserIDMustBeAUUID(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(testdb.SQLite(t, auth.App))
	user := &auth.User{ID: "user-1", Username: "alice", PasswordHash: "!", IsActive: true, DateJoined: time.Now().UTC()}
	if err := store.InsertUser(ctx, user); err != nil {
		t.Skip("such a user cannot be created any more:", err)
	}
	_, err := store.UserByID(ctx, "user-1")
	if !errors.Is(err, auth.ErrUserNotFound) {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	notes, err := os.ReadFile("../docs/upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(notes), "UUID") {
		t.Errorf("InsertUser stored the user %q, UserByID(%q) = ErrUserNotFound, and docs/upgrading.md never says UUID", user.ID, "user-1")
	}
}
