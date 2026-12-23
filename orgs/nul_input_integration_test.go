//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestNULInputOnPostgres(t *testing.T) { runNULInputContract(t, orgstest.Postgres()) }
