//go:build integration

package orgs_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestLifecycleOnPostgres(t *testing.T) { runLifecycleContract(t, orgstest.Postgres()) }
