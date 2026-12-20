//go:build integration

package auth_test

import (
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestUserCreatedHooksOnPostgres(t *testing.T) {
	runUserCreatedHookContract(t, func(t *testing.T) *database.DB {
		return testdb.Postgres(t, auth.App)
	})
}
