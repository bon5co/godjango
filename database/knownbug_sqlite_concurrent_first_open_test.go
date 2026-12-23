package database_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
)

// A server and a management command started together on a fresh deploy.
// Source: database.go sets busy_timeout(5000), so the second is meant to wait;
// switching a new file to WAL returns SQLITE_BUSY without waiting. The race
// shows in a few percent of rounds, so 500 rounds (dozens of failures).
func TestIssue74SQLiteConcurrentFirstOpenSucceeds(t *testing.T) {
	knownbug.Expect(t, 74, "of 1000 opens failed")
	ctx := context.Background()
	failures := 0
	var first error
	for range 500 {
		dsn := "sqlite:" + filepath.Join(t.TempDir(), "fresh.sqlite")
		var group sync.WaitGroup
		var mutex sync.Mutex
		start := make(chan struct{})
		for range 2 {
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				db, err := database.Open(ctx, database.DefaultSQLiteConfig(dsn))
				if err != nil {
					mutex.Lock()
					failures++
					first = err
					mutex.Unlock()
					return
				}
				_ = db.Close()
			}()
		}
		close(start)
		group.Wait()
	}
	if failures > 0 {
		t.Errorf("%d of 1000 opens failed: %v", failures, first)
	}
}
