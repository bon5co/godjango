//go:build integration

package web

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
)

func TestSignupDuplicateUsernameOnPostgreSQL(t *testing.T) {
	_, db, _ := newWebIntegrationDatabase(t)
	ctx := context.Background()
	server := newSignupRealServer(t, db)
	signupExerciseRealStore(t, server, func(username string) int {
		var count int
		if err := db.Bun().NewRaw(
			"SELECT count(*) FROM auth_users WHERE username = ?", auth.NormalizeUsername(username),
		).Scan(ctx, &count); err != nil {
			t.Fatal(err)
		}
		return count
	})
}
