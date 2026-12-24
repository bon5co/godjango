package orgs_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/orgs"
)

// A username is read in its NFKC form, as sign-in reads it: every spelling with
// that form names the account, and no other spelling does.
func TestSetOwnerCommandReadsEverySpellingOfAUsername(t *testing.T) {
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga := env.user("olga")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner})
		// Stored composed and in plain letters, whatever was typed.
		rene := env.user("rene\u0301")
		zoe := env.user("\uff3a\uff2f\uff25")

		command := orgs.Commands(management.ProjectServices{
			Database: func(context.Context) (*database.DB, func() error, error) { return env.db, nil, nil },
		})[0]
		run := func(username string) (string, error) {
			var out bytes.Buffer
			err := command.Run(context.Background(), []string{"acme", username}, management.Streams{Out: &out, Err: &out})
			return out.String(), err
		}

		for _, username := range []string{"ren\u00e9X", "zoe", "Rene\u0301"} {
			if out, err := run(username); err == nil || !strings.Contains(err.Error(), "no user has the username") {
				t.Errorf("setorgowner acme %+q = %q %v, want no such user", username, out, err)
			}
		}
		if env.role(acme, rene) != "" || env.role(acme, zoe) != "" {
			t.Fatal("a refused name wrote a membership")
		}

		for username, stored := range map[string]string{
			"rene\u0301":         "ren\u00e9",
			"ren\u00e9":          "ren\u00e9",
			"\uff3a\uff2f\uff25": "ZOE",
			"ZOE":                "ZOE",
		} {
			if out, err := run(username); err != nil || out != stored+" is an owner of acme.\n" {
				t.Errorf("setorgowner acme %+q = %q %v, want %+q named an owner", username, out, err, stored)
			}
		}
		if env.role(acme, rene) != "owner" || env.role(acme, zoe) != "owner" {
			t.Errorf("roles = %q and %q, want owner", env.role(acme, rene), env.role(acme, zoe))
		}
	})
}
