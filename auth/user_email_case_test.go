package auth_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestUsersByEmailFoldsTheCaseOfASCIILetters(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, _ *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		manager := auth.NewManager(store, auth.NewPasswordHasher())
		for username, email := range map[string]string{
			"jane": "Jane.Doe@Example.COM",
			"ann":  "ann@example.com",
			"ann2": "ANN@example.com",
			"jorg": "Jörg@example.com",
		} {
			if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: username, Email: email}); err != nil {
				t.Fatal(err)
			}
		}
		// Rows that did not come through the manager keep their domain as it is.
		for username, email := range map[string]string{
			"direct":  "Bo@Example.ORG",
			"unicode": "kim@BÜCHER.example",
		} {
			if err := store.InsertUser(ctx, &auth.User{Username: username, Email: email, DateJoined: time.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		for email, want := range map[string][]string{
			"jane.doe@example.com": {"Jane.Doe@example.com"},
			"JANE.DOE@EXAMPLE.COM": {"Jane.Doe@example.com"},
			"Jane.Doe@example.com": {"Jane.Doe@example.com"},
			"Ann@Example.com":      {"ANN@example.com", "ann@example.com"},
			"Jörg@example.com":     {"Jörg@example.com"},
			"JöRG@EXAMPLE.com":     {"Jörg@example.com"},
			"bo@example.org":       {"Bo@Example.ORG"},
			"kim@BÜCHER.example":   {"kim@BÜCHER.example"},
			"jane.doe@example.net": nil,
			"jane_doe@example.com": nil,
			"%@example.com":        nil,
			"jane.doe@example.co":  nil,
		} {
			for name, find := range map[string]func(context.Context, string) ([]*auth.User, error){
				"store": store.UsersByEmail, "manager": manager.UsersByEmail,
			} {
				users, err := find(ctx, email)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, user := range users {
					got = append(got, user.Email)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("%s: UsersByEmail(%q) = %v, want %v", name, email, got, want)
				}
			}
		}
	})
}
