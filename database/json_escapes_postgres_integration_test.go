//go:build integration

package database_test

import (
	"testing"

	"github.com/bon5co/godjango/internal/testdb"
)

func TestPostgresKeepsTheTextOfAJSONColumn(t *testing.T) {
	jsonKeepsItsText(t, testdb.Postgres(t))
}
