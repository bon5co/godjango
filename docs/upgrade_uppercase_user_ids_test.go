package docs_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
)

func TestTheUpgradeStepsKeepTheOrganizationsOfAnUppercaseUserID(t *testing.T) {
	ctx := context.Background()
	const id = "5F3C1A2B-9D4E-4F60-8A71-0123456789AB"
	db := testdb.SQLite(t, auth.App, orgs.App)
	turnExec(t, db,
		"INSERT INTO auth_users (id, username, email, password_hash, date_joined) VALUES "+
			"('"+id+"', 'carol', 'carol@example.com', '!', CURRENT_TIMESTAMP)",
		"INSERT INTO orgs_organizations VALUES ('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41', 'Carol', 'carol', '"+id+"', CURRENT_TIMESTAMP)",
		"INSERT INTO orgs_memberships VALUES ('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41', '"+id+"', 'owner', CURRENT_TIMESTAMP)",
	)
	// The upgrading project does what the notes say.
	if err := turnRun(t, db, turnUserIDStatements(t)); err != nil {
		t.Fatal(err)
	}
	users := auth.NewBunStore(db)
	user, err := users.UserByUsername(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}
	// Signing in and staying signed in work.
	if _, err := users.UserByID(ctx, user.ID); err != nil {
		t.Fatalf("UserByID(%q) = %v", user.ID, err)
	}
	store := orgs.NewStore(db)
	memberships, err := store.UserMemberships(ctx, user.ID)
	if err != nil || len(memberships) != 1 {
		t.Errorf("carol (%s) has %d memberships, %v, want the one that is stored", user.ID, len(memberships), err)
	}
	if _, err := store.PersonalOrganization(ctx, user.ID); err != nil {
		t.Errorf("personal organization of carol (%s): %v", user.ID, err)
	}
}
