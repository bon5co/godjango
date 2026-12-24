package orgs_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/orgs"
)

func TestSetOwnerCommand(t *testing.T) {
	ctx := context.Background()
	keepEachOwners(t, func(t *testing.T, env keepOwners) {
		olga, bob, dave := env.user("olga"), env.user("bob"), env.user("dave")
		acme := env.organization("acme", keepMember{olga, orgs.RoleOwner})
		env.deactivate(olga, dave)

		closed := 0
		services := management.ProjectServices{
			Database: func(context.Context) (*database.DB, func() error, error) {
				return env.db, func() error { closed++; return nil }, nil
			},
		}
		commands := orgs.Commands(services)
		if len(commands) != 1 || commands[0].Name != "setorgowner" || commands[0].Summary == "" {
			t.Fatalf("commands = %+v", commands)
		}
		run := func(args ...string) (string, int, error) {
			var out bytes.Buffer
			err := commands[0].Run(ctx, args, management.Streams{Out: &out, Err: &out, In: strings.NewReader("")})
			code := management.ExitOK
			var exit *management.ExitError
			if errors.As(err, &exit) {
				code = exit.Code
			} else if err != nil {
				code = -1
			}
			return out.String(), code, err
		}

		for _, args := range [][]string{nil, {"acme"}, {"acme", "bob", "more"}} {
			if out, code, err := run(args...); code != 2 || out != "" || !strings.Contains(err.Error(), "setorgowner <organization-slug> <username>") {
				t.Errorf("setorgowner %v = %d %q %v, want status 2 and the usage", args, code, out, err)
			}
		}
		if closed != 0 {
			t.Errorf("wrong usage opened the database %d times", closed)
		}
		for name, test := range map[string]struct {
			args []string
			says string
		}{
			"unknown organization": {[]string{"nobody", "bob"}, `no organization has the slug "nobody"`},
			"unknown user":         {[]string{"acme", "nobody"}, `no user has the username "nobody"`},
			"deactivated user":     {[]string{"acme", "dave"}, "deactivated"},
		} {
			out, code, err := run(test.args...)
			if code != 1 || out != "" || !strings.Contains(err.Error(), test.says) {
				t.Errorf("%s: %d %q %v, want status 1 and %q", name, code, out, err, test.says)
			}
		}
		if env.role(acme, bob) != "" || env.role(acme, dave) != "" {
			t.Error("a refused command wrote a membership")
		}

		out, code, err := run("acme", "bob")
		if code != 0 || err != nil || out != "bob is an owner of acme.\n" {
			t.Fatalf("setorgowner acme bob = %d %q %v", code, out, err)
		}
		if env.role(acme, bob) != "owner" || env.activeOwners(acme) != 1 {
			t.Errorf("bob is %q, active owners %d", env.role(acme, bob), env.activeOwners(acme))
		}
		if closed != 4 {
			t.Errorf("the database was closed %d times, want 4", closed)
		}

		broken := orgs.Commands(management.ProjectServices{
			Database: func(context.Context) (*database.DB, func() error, error) {
				return nil, nil, errors.New("database is down")
			},
		})
		for name, commands := range map[string][]management.Command{
			"no database":     broken,
			"no such service": orgs.Commands(management.ProjectServices{}),
		} {
			var exit *management.ExitError
			err := commands[0].Run(ctx, []string{"acme", "bob"}, management.Streams{})
			if !errors.As(err, &exit) || exit.Code != 1 {
				t.Errorf("%s: %v, want status 1", name, err)
			}
		}
	})
}
