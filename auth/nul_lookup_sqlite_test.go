package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

// Bun before v1.3.0 stripped NUL bytes from every argument, so "ro\x00ot" was
// looked up, and signed in, as "root". Since v1.3.0 it refuses to build the
// query instead. Either way no stored value holds a NUL, so the store answers
// what is true: nothing matches.
func TestLookupsByAValueWithANULByteMatchNothing(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(testdb.SQLite(t, auth.App))
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	password := "correct horse"
	root, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "root", Email: "root@example.com", Password: &password})
	if err != nil {
		t.Fatal(err)
	}

	if user, err := manager.Authenticate(ctx, "ro\x00ot", password); user != nil || err != nil {
		t.Errorf("Authenticate = %v, %v; want the answer for wrong credentials", user, err)
	}
	if user, err := store.UserByUsername(ctx, "ro\x00ot"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Errorf("UserByUsername = %v, %v; want ErrUserNotFound", user, err)
	}
	if user, err := store.UserByID(ctx, root.ID+"\x00"); !errors.Is(err, auth.ErrUserNotFound) {
		t.Errorf("UserByID = %v, %v; want ErrUserNotFound", user, err)
	}
	if users, err := store.UsersByEmail(ctx, "ro\x00ot@example.com"); len(users) != 0 || err != nil {
		t.Errorf("UsersByEmail = %v, %v; want no users", users, err)
	}
}
