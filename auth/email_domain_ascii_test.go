package auth_test

import (
	"context"
	"slices"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// Lower case turns two letters outside ASCII into ASCII ones: U+0130 into "i"
// and U+212A, the Kelvin sign, into "k". In a domain they stay as they are, so
// that no address becomes one of another domain.
func TestNormalizeEmailNeverMakesAnASCIILetterOfAnother(t *testing.T) {
	for input, want := range map[string]string{
		"ana@shopp\u0130ng.example":     "ana@shopp\u0130ng.example",
		"Ana@SHOPP\u0130NG.Example":     "Ana@shopp\u0130ng.example",
		"ana@\u212aIOSK.example":        "ana@\u212aiosk.example",
		"ana@SHOPPING.Example":          "ana@shopping.example",
		"ana@B\u00dcCHER.Example":       "ana@b\u00fccher.example",
		"ana@\u0394\u0395.Example":      "ana@\u03b4\u03b5.example",
		"\u0130\u212a@SHOPPING.example": "\u0130\u212a@shopping.example",
		"no address \u0130 \u212a":      "no address \u0130 \u212a",
	} {
		if got := auth.NormalizeEmail(input); got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestAnAddressAtALookalikeDomainIsNotTheAddressAtTheDomain(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, _ *database.DB, store *auth.BunStore) {
		ctx := context.Background()
		manager := auth.NewManager(store, auth.NewPasswordHasher())
		created := map[string]string{
			"ana":     "ana@shopping.example",
			"mallory": "mallory@shopp\u0130ng.example",
			"trent":   "trent@\u212aiosk.example",
		}
		for username, email := range created {
			user, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: username, Email: email})
			if err != nil {
				t.Fatal(err)
			}
			if user.Email != email {
				t.Errorf("%s is stored as %q, want %q", username, user.Email, email)
			}
		}
		for _, test := range []struct {
			typed string
			want  []string
		}{
			{"ana@SHOPPING.example", []string{"ana"}},
			{"ana@shopp\u0130ng.example", nil},
			{"mallory@shopping.example", nil},
			{"MALLORY@SHOPP\u0130NG.EXAMPLE", []string{"mallory"}},
			{"trent@kiosk.example", nil},
			{"trent@\u212aiosk.example", []string{"trent"}},
		} {
			users, err := manager.UsersByEmail(ctx, test.typed)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, user := range users {
				got = append(got, user.Username)
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("UsersByEmail(%q) = %v, want %v", test.typed, got, test.want)
			}
		}
	})
}
