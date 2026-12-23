package orgs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
)

// The framework sets busy_timeout=5000 on SQLite, so a write that finds another
// process writing (a management command, a second instance during a deploy)
// is meant to wait. Here the other writer holds the lock for 300ms, one
// sixteenth of the timeout.
//
// SQLite only. V1_SQLITE_OPTS is appended to the DSN to check a fix:
// V1_SQLITE_OPTS='?_txlock=immediate' makes this test pass.
func TestIssue74OrganizationWritesWaitForAnotherSQLiteWriter(t *testing.T) {
	knownbug.Expect(t, 74, "instead of waiting for the other writer")
	ctx := context.Background()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "shared.sqlite") + os.Getenv("V1_SQLITE_OPTS")
	open := func() *database.DB {
		db, err := database.Open(ctx, database.DefaultSQLiteConfig(dsn))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	server := open()
	testdb.Migrate(t, server, auth.App, orgs.App)
	other := open()

	manager := auth.NewManager(
		auth.NewBunStore(server, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook())),
		auth.NewPasswordHasher(),
	)
	olga, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "olga"})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	store := orgs.NewStore(server)
	acme, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Acme", OwnerID: olga.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddMembership(ctx, acme.ID, bob.ID, orgs.RoleMember); err != nil {
		t.Fatal(err)
	}

	writes := []struct {
		name string
		run  func() error
	}{
		{"create organization", func() error {
			_, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Globex", OwnerID: olga.ID})
			return err
		}},
		{"change a member's role", func() error {
			return store.ChangeMemberRole(ctx, acme.ID, olga.ID, bob.ID, orgs.RoleAdmin, nil)
		}},
		{"create invitation", func() error {
			_, _, err := store.CreateInvitation(ctx, orgs.NewInvitation{
				OrganizationID: acme.ID, Email: "c@example.com", Role: orgs.RoleMember,
				InvitedByID: olga.ID, Now: time.Now(),
			})
			return err
		}},
		{"rename (control: a single write statement)", func() error {
			return store.RenameOrganization(ctx, acme.ID, "Acme 2")
		}},
	}
	for _, write := range writes {
		t.Run(write.name, func(t *testing.T) {
			tx, err := other.Bun().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.NewRaw("UPDATE auth_users SET email = email").Exec(ctx); err != nil {
				t.Fatal(err)
			}
			started, done := time.Now(), make(chan error, 1)
			go func() { done <- write.run() }()
			time.Sleep(300 * time.Millisecond)
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatalf("failed after %v instead of waiting for the other writer: %v", time.Since(started).Round(time.Millisecond), err)
			}
		})
	}
}
