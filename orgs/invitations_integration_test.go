//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestInvitationsOnPostgres(t *testing.T) { runInvitationsContract(t, orgstest.Postgres()) }
