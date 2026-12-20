package orgs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/project"
)

type roleSettings struct{ roles orgs.RolePermissions }

func (roleSettings) Validate() error { return nil }

func (s roleSettings) OrganizationRoles() orgs.RolePermissions { return s.roles }

type plainSettings struct{}

func (plainSettings) Validate() error { return nil }

func TestProjectCheckValidatesTheDeclaredRoles(t *testing.T) {
	ctx := context.Background()
	check := func(settings project.Settings) error {
		t.Helper()
		configured, err := project.New(settings, auth.App, orgs.App)
		if err != nil {
			t.Fatal(err)
		}
		return configured.Check(ctx)
	}

	if err := check(roleSettings{}); err != nil {
		t.Fatalf("empty roles: %v", err)
	}
	if err := check(roleSettings{roles: orgs.RolePermissions{
		Member: []auth.Permission{"books.view_book"},
		Owner:  []auth.Permission{"books.delete_book"},
	}}); err != nil {
		t.Fatalf("valid roles: %v", err)
	}
	for _, test := range []struct {
		name  string
		roles orgs.RolePermissions
		want  []string
	}{
		{"not app.codename", orgs.RolePermissions{Admin: []auth.Permission{"change_book"}}, []string{"orgs.roles", "admin", "change_book", "app.codename"}},
		{"reserved label", orgs.RolePermissions{Member: []auth.Permission{"orgs.export"}}, []string{"orgs.roles", "orgs.export", "reserved"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := check(roleSettings{roles: test.roles})
			if err == nil {
				t.Fatal("project.Check passed with a bad role entry")
			}
			if !errors.Is(err, project.ErrCheckFailed) {
				t.Errorf("error %v does not wrap ErrCheckFailed", err)
			}
			for _, fragment := range test.want {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("error %q does not contain %q", err, fragment)
				}
			}
		})
	}
	// Registering the app without declaring roles at all is a configuration
	// error too, not a silent default.
	err := check(plainSettings{})
	if err == nil || !strings.Contains(err.Error(), "OrganizationRoles()") {
		t.Fatalf("settings without OrganizationRoles: %v", err)
	}
	// A project that does not register orgs is not asked.
	configured, err := project.New(plainSettings{}, auth.App)
	if err != nil {
		t.Fatal(err)
	}
	if err := configured.Check(ctx); err != nil {
		t.Fatalf("project without orgs: %v", err)
	}
}

func TestNewHandlersRefusesBadConfiguration(t *testing.T) {
	db := testdb.SQLite(t, auth.App, orgs.App)
	store := orgs.NewStore(db)
	send := func(context.Context, orgs.InvitationMessage) error { return nil }

	if _, err := orgs.NewHandlers(orgs.Config{Store: store, SendInvitation: send}); err != nil {
		t.Fatalf("valid configuration: %v", err)
	}
	for _, test := range []struct {
		name   string
		config orgs.Config
		want   string
	}{
		{"no store", orgs.Config{SendInvitation: send}, "store is required"},
		{"no sender", orgs.Config{Store: store}, "invitation sender is required"},
		{"bad role entry", orgs.Config{
			Store: store, SendInvitation: send,
			Roles: orgs.RolePermissions{Member: []auth.Permission{"nodot"}},
		}, `"nodot"`},
		{"reserved role entry", orgs.Config{
			Store: store, SendInvitation: send,
			Roles: orgs.RolePermissions{Owner: []auth.Permission{"orgs.anything"}},
		}, `"orgs.anything"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			handlers, err := orgs.NewHandlers(test.config)
			if err == nil || handlers != nil {
				t.Fatalf("NewHandlers = %v, %v; want an error", handlers, err)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q does not contain %q", err, test.want)
			}
		})
	}
}
