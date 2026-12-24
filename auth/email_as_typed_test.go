package auth_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// A database folds the case of ASCII letters only, so an address is asked for
// as it was typed, and also as CreateUser would have stored it: with the domain
// in lower case.
func TestUsersByEmailFindsAnAddressAsItWasTyped(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, _ *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		manager := auth.NewManager(store, auth.NewPasswordHasher())
		// Stored by an import, a script or an earlier system.
		for username, email := range map[string]string{
			"info":   "info@BÜCHER.example",
			"sam":    "sam@BÜCHER.example",
			"spaced": " root@example.com ",
		} {
			if err := store.InsertUser(ctx, &auth.User{Username: username, Email: email, DateJoined: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.InsertUser(ctx, &auth.User{Username: "nomail", DateJoined: time.Now()}); err != nil {
			t.Fatal(err)
		}
		// Stored by sign-up, which lower-cases the domain.
		for username, email := range map[string]string{
			"anna": "Anna@BÜCHER.example",
			"sam2": "sam@BÜCHER.example",
		} {
			if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: username, Email: email}); err != nil {
				t.Fatal(err)
			}
		}
		for _, test := range []struct {
			typed string
			want  []string
		}{
			{"info@BÜCHER.example", []string{"info"}},
			{"INFO@BÜCHER.EXAMPLE", []string{"info"}},
			{"  info@BÜCHER.example\t", []string{"info"}},
			// Another case of a letter outside ASCII is another stored address.
			{"info@bücher.example", nil},
			{"Anna@bücher.example", []string{"anna"}},
			{"anna@BÜCHER.example", []string{"anna"}},
			{"ANNA@BÜCHER.EXAMPLE", []string{"anna"}},
			{" anna@BÜCHER.example ", []string{"anna"}},
			// Both are this address.
			{"sam@BÜCHER.example", []string{"sam", "sam2"}},
			{"sam@bücher.example", []string{"sam2"}},
			{" root@example.com ", []string{"spaced"}},
			{"nobody@BÜCHER.example", nil},
			// Spaces alone are not the address of the accounts that have none.
			{"   ", nil},
		} {
			users, err := manager.UsersByEmail(ctx, test.typed)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, user := range users {
				got = append(got, user.Username)
			}
			slices.Sort(got)
			if !slices.Equal(got, test.want) {
				t.Errorf("UsersByEmail(%q) = %v, want %v", test.typed, got, test.want)
			}
		}
	})
}
