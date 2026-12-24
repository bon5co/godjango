package auth_test

import (
	"testing"

	"github.com/bon5co/godjango/auth"
)

// A request that passes no session middleware has a nil session.
func TestLoginAndLogoutWithoutASessionReturnAnError(t *testing.T) {
	user := &auth.User{ID: "7d0c4c0e-3b7a-4c52-9a53-2f4b1d2c9a11", PasswordHash: "encoded"}
	if err := auth.Login(nil, user, []byte("session-secret")); err == nil {
		t.Error("Login without a session succeeded")
	}
	if err := auth.Logout(nil); err == nil {
		t.Error("Logout without a session succeeded")
	}
}
