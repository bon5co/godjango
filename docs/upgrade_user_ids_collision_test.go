package docs_test

import (
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
)

// Two users whose ids spell one UUID cannot both have it. The statements say so
// and change nothing, and the line docs/upgrading.md gives lets them through.
func TestTwoIDsOfOneUUIDStopTheUpgradeStepsUntilOneGetsAnother(t *testing.T) {
	const (
		lower = "3b2c3d4e-5f60-4b7c-9d8e-0f1a2b3c4d5e"
		upper = "3B2C3D4E-5F60-4B7C-9D8E-0F1A2B3C4D5E"
		other = "4c3d4e5f-6071-4c8d-8e9f-1a2b3c4d5e6f"
	)
	db := testdb.SQLite(t, auth.App, orgs.App)
	turnExec(t, db,
		"INSERT INTO auth_users (id, username, email, password_hash, date_joined) VALUES "+
			"('"+lower+"', 'lena', 'lena@example.com', '!', CURRENT_TIMESTAMP), "+
			"('"+upper+"', 'uma', 'uma@example.com', '!', CURRENT_TIMESTAMP), "+
			"('user-1', 'alice', 'alice@example.com', '!', CURRENT_TIMESTAMP)",
	)
	statements := turnUserIDStatements(t)
	if err := turnRun(t, db, statements); err == nil || !strings.Contains(err.Error(), "UNIQUE constraint failed: auth_users.id") {
		t.Fatalf("two ids of one UUID: %v, want a unique failure", err)
	}
	for username, id := range map[string]string{"lena": lower, "uma": upper, "alice": "user-1"} {
		if got := turnColumn(t, db, "SELECT id FROM auth_users WHERE username = '"+username+"'"); got != id {
			t.Errorf("after the failure %s is %q, want %q", username, got, id)
		}
	}

	first := 0
	for first < len(statements) && !strings.HasPrefix(statements[first], "UPDATE auth_users") {
		first++
	}
	own := "UPDATE new_user_ids SET new = '" + other + "' WHERE old = '" + upper + "'"
	complete := append(append(append([]string{}, statements[:first]...), own), statements[first:]...)
	if err := turnRun(t, db, complete); err != nil {
		t.Fatal(err)
	}
	for username, id := range map[string]string{"lena": lower, "uma": other} {
		if got := turnColumn(t, db, "SELECT id FROM auth_users WHERE username = '"+username+"'"); got != id {
			t.Errorf("%s is %q, want %q", username, got, id)
		}
	}
}
