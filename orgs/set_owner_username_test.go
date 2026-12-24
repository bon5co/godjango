package orgs_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/orgs"
)

// A username is read in its NFKC form everywhere: the account created as
// "ＺＯＥ" signs in, and has its password changed, under that spelling.
func TestSetOrgOwnerReadsAUsernameAsAuthDoes(t *testing.T) {
	ctx := context.Background()
	db := testdb.SQLite(t, auth.App, orgs.App)
	manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
	if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "ＺＯＥ", Email: "zoe@example.com"}); err != nil {
		t.Fatal(err)
	}
	store := orgs.NewStore(db)
	owner, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "olga", Email: "olga@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateOrganization(ctx, orgs.NewOrganization{Name: "Acme", Slug: "acme", OwnerID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	if err := manager.ChangePassword(ctx, "ＺＯＥ", "correct-horse-9"); err != nil {
		t.Fatal(err)
	}
	command := orgs.Commands(management.ProjectServices{
		Database: func(context.Context) (*database.DB, func() error, error) { return db, nil, nil },
	})[0]
	var out bytes.Buffer
	if err := command.Run(ctx, []string{"acme", "ＺＯＥ"}, management.Streams{Out: &out, Err: &out}); err != nil {
		t.Errorf("setorgowner acme ＺＯＥ = %v", err)
	}
}
