package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
)

// The defaults expire the single connection after 30s idle (30m lifetime);
// here the idle time is shortened. Invariant: an open handle keeps its data.
func TestIssue61SQLiteMemoryDatabaseSurvivesIdleExpiry(t *testing.T) {
	knownbug.Expect(t, 61, "no such table: notes")
	ctx := context.Background()
	config := database.DefaultSQLiteConfig("sqlite::memory:")
	config.ConnMaxIdleTime = 20 * time.Millisecond
	db, err := database.Open(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Bun().ExecContext(ctx, "CREATE TABLE notes (id integer)"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := db.Bun().ExecContext(ctx, "INSERT INTO notes VALUES (1)"); err != nil {
		t.Errorf("after idle expiry: %v", err)
	}
}
