//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestInvitationInviterValidityOnPostgres(t *testing.T) {
	runInvitationInviterContract(t, orgstest.Postgres())
}
