//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestHTTPOnPostgres(t *testing.T) { runHTTPContract(t, orgstest.Postgres()) }
