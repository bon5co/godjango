//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/project"
)

func TestOrgsOnPostgres(t *testing.T) {
	runOrgsContract(t, func(t *testing.T, apps ...project.App) *database.DB {
		return testdb.Postgres(t, apps...)
	})
}
