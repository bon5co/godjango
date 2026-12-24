package docs_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/google/uuid"
)

// turnUserIDStatements are the statements docs/upgrading.md gives to move users
// to UUIDs, without the commands of the sqlite3 shell and the comments.
func turnUserIDStatements(t *testing.T) []string {
	t.Helper()
	notes, err := os.ReadFile("upgrading.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(notes), "\n### User ids are UUIDs\n")
	if !found {
		t.Fatal("upgrading.md has no section on user ids")
	}
	_, after, found = strings.Cut(after, "\n```sql\n")
	block, _, closed := strings.Cut(after, "\n```\n")
	if !found || !closed {
		t.Fatal("the section has no statements")
	}
	var statements []string
	for _, statement := range strings.Split(strings.Replace(block, ".bail on\n", "", 1), ";") {
		if statement = strings.TrimSpace(statement); statement != "" {
			statements = append(statements, statement)
		}
	}
	return statements
}

// turnRun runs the statements on one connection and stops at the first that
// fails, as the shell does with .bail on.
func turnRun(t *testing.T, db *database.DB, statements []string) error {
	t.Helper()
	ctx := context.Background()
	connection, err := db.Bun().DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	for _, statement := range statements {
		if _, err := connection.ExecContext(ctx, statement); err != nil {
			// Leaving the shell undoes the transaction.
			_, _ = connection.ExecContext(ctx, "ROLLBACK")
			_, _ = connection.ExecContext(ctx, "DROP TABLE IF EXISTS new_user_ids")
			return err
		}
	}
	return nil
}

func turnExec(t *testing.T, db *database.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Bun().ExecContext(context.Background(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

func turnColumn(t *testing.T, db *database.DB, query string) string {
	t.Helper()
	var value sql.NullString
	if err := db.Bun().NewRaw(query).Scan(context.Background(), &value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value.String
}

const turnCarol = "6f1f3f0e-7b2a-4c1d-9e8f-00000000000a"

// foldSpellings are users whose id is a UUID in another spelling than the one
// it keeps.
var foldSpellings = []struct{ username, stored, moved string }{
	{"dave", "5F3C1A2B-9D4E-4F60-8A71-0123456789AB", "5f3c1a2b-9d4e-4f60-8a71-0123456789ab"},
	{"erin", "{7a1B2c3D-4E5F-4a6b-8C7d-9E0F1a2b3C4d}", "7a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"},
	{"frank", "URN:UUID:8B2C3D4E-5F60-4B7C-9D8E-0F1A2B3C4D5E", "8b2c3d4e-5f60-4b7c-9d8e-0f1a2b3c4d5e"},
	{"grace", "9C3D4E5F60714C8D8E9F1A2B3C4D5E6F", "9c3d4e5f-6071-4c8d-8e9f-1a2b3c4d5e6f"},
}

// foldNoSpellings look like a UUID and are none, so they get a new id.
var foldNoSpellings = map[string]string{
	"heidi": "{0A1B2C3D4E5F4A6B8C7D9E0F1A2B3C4D}",
	"ivan":  "urn:uuid:1a2b3c4d5e6f4a6b8c7d9e0f1a2b3c4d",
	"judy":  "zzzz3c4d5e6f4a6b8c7d9e0f1a2b3c4d",
	"ken":   "(2a2b3c4d-5e6f-4a6b-8c7d-9e0f1a2b3c4d)",
}

// foldSeed adds those users. Each owns a personal organization and is an admin
// of Acme; each with a UUID has invited the next, who has accepted.
func foldSeed(t *testing.T, db *database.DB, organizations bool) {
	t.Helper()
	ids := map[string]string{}
	for _, user := range foldSpellings {
		ids[user.username] = user.stored
	}
	for username, id := range foldNoSpellings {
		ids[username] = id
	}
	organization := 0
	for username, id := range ids {
		turnExec(t, db,
			"INSERT INTO auth_users (id, username, email, password_hash, date_joined) VALUES "+
				"('"+id+"', '"+username+"', '"+username+"@example.com', '!', CURRENT_TIMESTAMP)",
			"INSERT INTO auth_user_groups VALUES ('"+id+"', 'g1')",
			"INSERT INTO books VALUES ('"+username+"', '"+id+"')",
		)
		if !organizations {
			continue
		}
		organization++
		personal := fmt.Sprintf("1d6f1a3c-7a3e-4a53-9a5e-%012d", organization)
		turnExec(t, db,
			"INSERT INTO orgs_organizations VALUES ('"+personal+"', '"+username+"', '"+username+"', '"+id+"', CURRENT_TIMESTAMP)",
			"INSERT INTO orgs_memberships VALUES ('"+personal+"', '"+id+"', 'owner', CURRENT_TIMESTAMP), "+
				"('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', '"+id+"', 'admin', CURRENT_TIMESTAMP)",
		)
	}
	if !organizations {
		return
	}
	for index, inviter := range foldSpellings {
		accepted := foldSpellings[(index+1)%len(foldSpellings)]
		turnExec(t, db, "INSERT INTO orgs_invitations (id, organization_id, email, role, token_hash, invited_by_id, created_at, expires_at, accepted_at, accepted_by_id) "+
			"VALUES ('"+inviter.username+"', '0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', '"+accepted.username+"@example.com', 'admin', '"+inviter.username+"', '"+
			inviter.stored+"', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, '"+accepted.stored+"')")
	}
}

// foldExpectMoved checks those users after the statements.
func foldExpectMoved(t *testing.T, db *database.DB, organizations bool) {
	t.Helper()
	ctx := context.Background()
	users := auth.NewBunStore(db)
	id := func(username string) string {
		user, err := users.UserByUsername(ctx, username)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := users.UserByID(ctx, user.ID); err != nil {
			t.Errorf("UserByID of %s: %v", username, err)
		}
		parsed, err := uuid.Parse(user.ID)
		if err != nil || parsed.String() != user.ID {
			t.Errorf("%s has the id %q, want a UUID written in full: %v", username, user.ID, err)
		}
		return user.ID
	}
	for _, user := range foldSpellings {
		if got := id(user.username); got != user.moved {
			t.Errorf("%s has the id %q, want %q", user.username, got, user.moved)
		}
	}
	for username, old := range foldNoSpellings {
		// A new id is none that could be read out of the old one.
		if got := id(username); strings.Contains(strings.ToLower(old), got[:8]) {
			t.Errorf("%s has the id %q, want a new one, not one from %q", username, got, old)
		}
	}
	usernames := []string{}
	for _, user := range foldSpellings {
		usernames = append(usernames, user.username)
	}
	for username := range foldNoSpellings {
		usernames = append(usernames, username)
	}
	for _, username := range usernames {
		moved := id(username)
		want := map[string]string{
			"SELECT user_id FROM auth_user_groups WHERE user_id = '" + moved + "'": moved,
			"SELECT owner_id FROM books WHERE title = '" + username + "'":          moved,
		}
		if organizations {
			store := orgs.NewStore(db)
			memberships, err := store.UserMemberships(ctx, moved)
			if err != nil || len(memberships) != 2 {
				t.Errorf("%s has %d memberships, %v, want 2", username, len(memberships), err)
			}
			if _, err := store.PersonalOrganization(ctx, moved); err != nil {
				t.Errorf("personal organization of %s: %v", username, err)
			}
		}
		for query, value := range want {
			if got := turnColumn(t, db, query); got != value {
				t.Errorf("%s = %q, want %q", query, got, value)
			}
		}
	}
	if !organizations {
		return
	}
	for index, inviter := range foldSpellings {
		accepted := foldSpellings[(index+1)%len(foldSpellings)]
		for column, value := range map[string]string{"invited_by_id": inviter.moved, "accepted_by_id": accepted.moved} {
			query := "SELECT " + column + " FROM orgs_invitations WHERE id = '" + inviter.username + "'"
			if got := turnColumn(t, db, query); got != value {
				t.Errorf("%s = %q, want %q", query, got, value)
			}
		}
	}
}

// turnIDsOfTheirOwn seeds what a project that chose its ids can hold.
func turnIDsOfTheirOwn(t *testing.T, db *database.DB, organizations bool) {
	t.Helper()
	turnExec(t, db,
		"INSERT INTO auth_users (id, username, email, password_hash, date_joined) VALUES "+
			"('user-1', 'alice', 'alice@example.com', '!', CURRENT_TIMESTAMP), "+
			"('42', 'bob', 'bob@example.com', '!', CURRENT_TIMESTAMP), "+
			"('"+turnCarol+"', 'carol', 'carol@example.com', '!', CURRENT_TIMESTAMP)",
		"INSERT INTO auth_groups VALUES ('g1', 'editors')",
		"INSERT INTO auth_user_groups VALUES ('user-1', 'g1')",
		"INSERT INTO auth_permissions VALUES ('p1', 'books.add_book')",
		"INSERT INTO auth_user_permissions VALUES ('42', 'p1')",
		"CREATE TABLE books (title text, owner_id text REFERENCES auth_users(id))",
		"INSERT INTO books VALUES ('Dune', 'user-1')",
	)
	if !organizations {
		return
	}
	turnExec(t, db,
		"INSERT INTO orgs_organizations VALUES ('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41', 'Alice', 'alice', 'user-1', CURRENT_TIMESTAMP), "+
			"('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', 'Acme', 'acme', NULL, CURRENT_TIMESTAMP)",
		"INSERT INTO orgs_memberships VALUES "+
			"('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41', 'user-1', 'owner', CURRENT_TIMESTAMP), "+
			"('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', 'user-1', 'owner', CURRENT_TIMESTAMP), "+
			"('0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', '42', 'member', CURRENT_TIMESTAMP)",
		"INSERT INTO orgs_invitations (id, organization_id, email, role, token_hash, invited_by_id, created_at, expires_at, accepted_at, accepted_by_id) "+
			"VALUES ('i1', '0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42', 'bob@example.com', 'member', 'hash', 'user-1', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, '42')",
	)
}

func TestTheUpgradeStepsMoveUsersToUUIDs(t *testing.T) {
	ctx := context.Background()
	for name, organizations := range map[string]bool{"with organizations": true, "without organizations": false} {
		t.Run(name, func(t *testing.T) {
			var db *database.DB
			statements := turnUserIDStatements(t)
			if organizations {
				db = testdb.SQLite(t, auth.App, orgs.App)
			} else {
				db = testdb.SQLite(t, auth.App)
				statements = turnWithout(statements, "UPDATE orgs_")
			}
			turnIDsOfTheirOwn(t, db, organizations)
			foldSeed(t, db, organizations)
			store := auth.NewBunStore(db)
			if _, err := store.UserByID(ctx, "user-1"); !errors.Is(err, auth.ErrUserNotFound) {
				t.Fatalf("UserByID of an id of the project's own = %v, want ErrUserNotFound", err)
			}

			// A column of the project's own that is forgotten stops it all.
			if err := turnRun(t, db, statements); err == nil || !strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
				t.Fatalf("with a column left out: %v, want a foreign key failure", err)
			}
			if got := turnColumn(t, db, "SELECT id FROM auth_users WHERE username = 'alice'"); got != "user-1" {
				t.Fatalf("after the failure alice is %q, want nothing changed", got)
			}

			// With the statement for that column, before the table of new ids goes.
			own := "UPDATE books SET owner_id = (SELECT new FROM new_user_ids WHERE old = owner_id) " +
				"WHERE owner_id IN (SELECT old FROM new_user_ids)"
			last := len(statements) - 2
			if !strings.HasPrefix(statements[last], "DROP TABLE new_user_ids") {
				t.Fatalf("the statements end in %q", statements[last:])
			}
			complete := append(append(append([]string{}, statements[:last]...), own), statements[last:]...)
			if err := turnRun(t, db, complete); err != nil {
				t.Fatal(err)
			}

			moved := map[string]string{}
			for _, username := range []string{"alice", "bob", "carol"} {
				user, err := store.UserByUsername(ctx, username)
				if err != nil {
					t.Fatal(err)
				}
				parsed, err := uuid.Parse(user.ID)
				if err != nil || parsed.String() != user.ID {
					t.Errorf("%s has the id %q, want a UUID written in full: %v", username, user.ID, err)
				}
				if _, err := store.UserByID(ctx, user.ID); err != nil {
					t.Errorf("UserByID of %s: %v", username, err)
				}
				moved[username] = user.ID
			}
			if moved["carol"] != turnCarol || moved["alice"] == moved["bob"] {
				t.Errorf("ids = %v, want carol's kept and two new ones", moved)
			}
			want := map[string]string{
				"SELECT user_id FROM auth_user_groups WHERE user_id = (SELECT id FROM auth_users WHERE username = 'alice')": moved["alice"],
				"SELECT user_id FROM auth_user_permissions":                                                                 moved["bob"],
				"SELECT owner_id FROM books WHERE title = 'Dune'":                                                           moved["alice"],
			}
			if organizations {
				for query, id := range map[string]string{
					"SELECT personal_user_id FROM orgs_organizations WHERE slug = 'alice'": moved["alice"],
					"SELECT user_id FROM orgs_memberships WHERE role = 'member'":           moved["bob"],
					"SELECT invited_by_id FROM orgs_invitations WHERE id = 'i1'":           moved["alice"],
					"SELECT accepted_by_id FROM orgs_invitations WHERE id = 'i1'":          moved["bob"],
				} {
					want[query] = id
				}
				memberships, err := orgs.NewStore(db).UserMemberships(ctx, moved["alice"])
				if err != nil || len(memberships) != 2 {
					t.Errorf("alice has %d memberships, %v, want 2", len(memberships), err)
				}
			}
			for query, id := range want {
				if got := turnColumn(t, db, query); got != id {
					t.Errorf("%s = %q, want %q", query, got, id)
				}
			}
			foldExpectMoved(t, db, organizations)
		})
	}
}

func turnWithout(statements []string, prefix string) []string {
	var kept []string
	for _, statement := range statements {
		if !strings.HasPrefix(statement, prefix) {
			kept = append(kept, statement)
		}
	}
	return kept
}
