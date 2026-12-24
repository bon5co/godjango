package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
)

type timingStore map[string]*auth.User

func (store timingStore) InsertUser(_ context.Context, user *auth.User) error {
	store[user.Username] = user
	return nil
}

func (store timingStore) UserByUsername(_ context.Context, name string) (*auth.User, error) {
	if user, ok := store[name]; ok {
		return user, nil
	}
	return nil, auth.ErrUserNotFound
}

func TestUnusablePasswordCostsAsMuchAsAMissingUser(t *testing.T) {
	ctx := context.Background()
	manager := auth.NewManager(timingStore{}, auth.NewPasswordHasher())
	// Password: nil is how an invited or single-sign-on account is created.
	if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "sso-user"}); err != nil {
		t.Fatal(err)
	}
	measure := func(name string) time.Duration {
		start := time.Now()
		if user, err := manager.Authenticate(ctx, name, "guess"); user != nil || err != nil {
			t.Fatalf("%s: user=%v err=%v", name, user, err)
		}
		return time.Since(start)
	}
	missing, unusable := measure("no-such-user"), measure("sso-user")
	if unusable < missing/10 {
		t.Errorf("missing user took %s, existing unusable-password user took %s: existence is observable", missing, unusable)
	}
}
