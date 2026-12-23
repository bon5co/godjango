//go:build integration

package auth_test

import (
	"context"
	"errors"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
)

// Source: auth.ErrUserNotFound ("user not found") is the contract for a lookup
// that matches nothing, and the two supported databases should agree, so that
// an app tested on SQLite does not answer 500 where it answered 404.
func TestIssue83UserByIDWithAMalformedIDIsNotFound(t *testing.T) {
	knownbug.Expect(t, 83, "invalid input syntax for type uuid: \"42\" (SQLSTATE 22P02), want ErrUserNotFound")
	store := auth.NewBunStore(testdb.Postgres(t, auth.App))
	_, err := store.UserByID(context.Background(), "42")
	if !errors.Is(err, auth.ErrUserNotFound) {
		t.Errorf("UserByID(\"42\") = %v, want ErrUserNotFound", err)
	}
}
