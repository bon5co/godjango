//go:build integration

package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/bon5co/godjango/internal/testdb"
)

func init() { sessDialects["postgres"] = testdb.Postgres }

// sessWaitFor polls until a backend of this database matches the condition of
// pg_stat_activity.
func sessWaitFor(t *testing.T, count func(context.Context) (int, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	for {
		waiting, err := count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
