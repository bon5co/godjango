//go:build integration

package auth_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestSecondSweepWaitsForItsTurnAndEachRowIsDeletedOnce(t *testing.T) {
	ctx := context.Background()
	db := testdb.Postgres(t, auth.App)
	store := auth.NewBunStore(db)
	past, later := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	const expired = 200
	for i := range expired + 3 {
		expiresAt := past
		if i >= expired {
			expiresAt = later
		}
		if err := store.CreateSession(ctx, auth.StoredSession{Key: fmt.Sprint("k", i), Data: []byte("x"), ExpiresAt: expiresAt}); err != nil {
			t.Fatal(err)
		}
	}
	// A request holds one row, so the first sweep cannot finish yet.
	request, err := db.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer request.Rollback()
	if _, err := request.ExecContext(ctx, "SELECT 1 FROM auth_sessions WHERE session_key = 'k7' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	type result struct {
		deleted int64
		err     error
	}
	results := make(chan result, 2)
	sweep := func() {
		deleted, err := store.DeleteExpiredSessions(ctx, time.Now())
		results <- result{deleted, err}
	}
	waiting := func(condition string) func(context.Context) (int, error) {
		return func(ctx context.Context) (int, error) {
			var count int
			err := db.Bun().NewRaw("SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND "+condition).Scan(ctx, &count)
			return count, err
		}
	}
	go sweep()
	sessWaitFor(t, waiting("wait_event_type = 'Lock'"))
	go sweep()
	sessWaitFor(t, waiting("wait_event = 'advisory'"))
	if err := request.Commit(); err != nil {
		t.Fatal(err)
	}
	var deleted int64
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Error(got.err)
		}
		deleted += got.deleted
	}
	if deleted != expired {
		t.Errorf("deleted = %d, want each of the %d expired rows once", deleted, expired)
	}
	if rows := sessCount(t, db, "auth_sessions"); rows != 3 {
		t.Errorf("rows left = %d, want the 3 that have not expired", rows)
	}
}
