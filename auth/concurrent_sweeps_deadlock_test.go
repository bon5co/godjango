//go:build integration

package auth_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

// Order of events: sweep 1 locks a, then waits on gate. A save moves b to the
// front of the expiry index. Sweep 2 locks b, then waits on a. The gate opens,
// sweep 1 reaches b: deadlock. The planner is told to use the expiry index, as
// it does on its own once the table is large.
func TestConcurrentSweepsDoNotDeadlock(t *testing.T) {
	ctx := context.Background()
	admin := testdb.Postgres(t, auth.App)
	var name string
	if err := admin.Bun().NewRaw("SELECT current_database()").Scan(ctx, &name); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"enable_seqscan", "enable_bitmapscan"} {
		if _, err := admin.Bun().ExecContext(ctx, "ALTER DATABASE "+name+" SET "+setting+" = off"); err != nil {
			t.Fatal(err)
		}
	}
	parsed, err := url.Parse(testdb.PostgresDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	db, err := database.Open(ctx, database.DefaultConfig(parsed.String()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := auth.NewBunStore(db)
	now := time.Now()
	write := func(store func(context.Context, auth.StoredSession) error, key string, age time.Duration) {
		if err := store(ctx, auth.StoredSession{Key: key, Data: []byte("x"), ExpiresAt: now.Add(-age)}); err != nil {
			t.Fatal(err)
		}
	}
	save := func(key string, age time.Duration) { write(store.CreateSession, key, age) }
	save("a", 3*time.Hour)
	save("gate", 2*time.Hour)
	save("b", time.Hour)

	gate, err := db.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Rollback()
	if _, err := gate.ExecContext(ctx, "SELECT 1 FROM auth_sessions WHERE session_key = 'gate' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	waitForBlocked := func(want int) {
		deadline := time.Now().Add(15 * time.Second)
		for {
			var blocked int
			if err := admin.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(ctx, &blocked); err != nil {
				t.Fatal(err)
			}
			if blocked >= want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("only %d of %d sweeps blocked", blocked, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	results := make(chan error, 2)
	sweep := func() {
		_, err := store.DeleteExpiredSessions(ctx, now)
		results <- err
	}
	go sweep()
	waitForBlocked(1)
	write(store.UpdateSession, "b", 4*time.Hour)
	go sweep()
	waitForBlocked(2)
	if err := gate.Commit(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Errorf("sweep: %v", err)
		}
	}
}
