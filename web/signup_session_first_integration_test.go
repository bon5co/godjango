//go:build integration

package web_test

import (
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestSignupLooksForTheSessionBeforeItCreatesTheAccountOnPostgreSQL(t *testing.T) {
	turnSignupAndSession(t, testdb.Postgres(t, auth.App))
}
