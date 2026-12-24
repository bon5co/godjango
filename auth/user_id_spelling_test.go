package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestUserByIDTakesAnySpellingOfTheUUIDAndNothingElse(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		manager := auth.NewManager(store, auth.NewPasswordHasher())
		user, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		upper := strings.ToUpper(user.ID)
		for _, id := range []string{
			user.ID, upper, "{" + user.ID + "}", "{" + upper + "}",
			strings.ReplaceAll(user.ID, "-", ""), "urn:uuid:" + user.ID,
		} {
			found, err := manager.UserByID(ctx, id)
			if err != nil || found.ID != user.ID {
				t.Errorf("UserByID(%q) = %v, %v", id, found, err)
			}
		}
		for _, id := range []string{
			"", "42", "alice", user.ID + "x", "x" + user.ID + "y", "(" + user.ID + ")",
			user.ID + "' OR '1'='1", "00000000-0000-0000-0000-000000000000",
		} {
			if found, err := manager.UserByID(ctx, id); !errors.Is(err, auth.ErrUserNotFound) {
				t.Errorf("UserByID(%q) = %v, %v, want ErrUserNotFound", id, found, err)
			}
		}
		if db.Dialect() != "sqlite" {
			return
		}
		// An id is text on SQLite: one stored in another spelling is found by it.
		imported := &auth.User{ID: "6F1F3F0E-0000-4000-8000-00000000000A", Username: "bob", DateJoined: time.Now()}
		if err := store.InsertUser(ctx, imported); err != nil {
			t.Fatal(err)
		}
		if found, err := store.UserByID(ctx, imported.ID); err != nil || found.Username != "bob" {
			t.Errorf("UserByID of a row stored in upper case = %v, %v", found, err)
		}
	})
}
