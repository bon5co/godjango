//go:build integration

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
)

func TestSessionExtensionWaitsForABusyRowWhateverTheDefaultIsolation(t *testing.T) {
	for _, level := range isolationLevels() {
		t.Run(isolationName(level), func(t *testing.T) {
			ctx := context.Background()
			db := isolationDB(t, level)
			store := auth.NewBunStore(db)
			later := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
			if err := store.CreateSession(ctx, auth.StoredSession{Key: "busy", Data: []byte("x"), ExpiresAt: later}); err != nil {
				t.Fatal(err)
			}
			competing, err := db.Bun().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer competing.Rollback()
			if _, err := competing.ExecContext(ctx, "UPDATE auth_sessions SET data = data WHERE session_key = 'busy'"); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- store.ExtendSession(ctx, "busy", later.Add(time.Hour)) }()
			sessWaitFor(t, func(ctx context.Context) (int, error) {
				var waiting int
				err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'").Scan(ctx, &waiting)
				return waiting, err
			})
			if err := competing.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Errorf("ExtendSession of a row another request committed first = %v", err)
			}
		})
	}
}
