package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestRecordLoginStoresTheMomentOfTheLogin(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(testdb.SQLite(t, auth.App))
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	user, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if user.LastLogin != nil {
		t.Fatalf("a new user already has a last login: %v", user.LastLogin)
	}
	if err := manager.RecordLogin(ctx, user); err != nil {
		t.Fatal(err)
	}
	stored, err := manager.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if user.LastLogin == nil || stored.LastLogin == nil || !stored.LastLogin.Equal(*user.LastLogin) {
		t.Fatalf("last login in memory %v, stored %v", user.LastLogin, stored.LastLogin)
	}
	if err := manager.RecordLogin(ctx, &auth.User{ID: "6f1f3f0e-0000-4000-8000-000000000000"}); !errors.Is(err, auth.ErrUserNotFound) {
		t.Fatalf("RecordLogin of a deleted user = %v, want ErrUserNotFound", err)
	}
}

type storeWithoutLastLogin struct{ auth.UserStore }

func TestRecordLoginDoesNothingWithoutTheCapability(t *testing.T) {
	manager := auth.NewManager(storeWithoutLastLogin{}, auth.NewPasswordHasher())
	user := &auth.User{ID: "1"}
	if err := manager.RecordLogin(context.Background(), user); err != nil || user.LastLogin != nil {
		t.Fatalf("RecordLogin = %v, last login %v", err, user.LastLogin)
	}
}
