//go:build integration

// Needs PgBouncer in transaction mode with max_prepared_statements=0 in front of
// the GODJANGO_TEST_DATABASE_URL server, and its address in
// GODJANGO_TEST_PGBOUNCER_URL.

package database_test

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/project"
)

type poolerSettings struct{}

func (poolerSettings) Validate() error { return nil }

// Signup with the organizations hook, login, session save, migrate and status
// with the framework's default pool config. Source: invariant; a hosted
// PostgreSQL URL that points at a transaction pooler is an ordinary
// DATABASE_URL, and no document names a required DSN option.
func TestDefaultConfigWorksBehindTransactionPooler(t *testing.T) {
	pooler := os.Getenv("GODJANGO_TEST_PGBOUNCER_URL")
	if pooler == "" {
		t.Skip("GODJANGO_TEST_PGBOUNCER_URL is not set")
	}
	poolerURL, err := url.Parse(pooler)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := net.DialTimeout("tcp", poolerURL.Host, time.Second)
	if err != nil {
		t.Fatalf("PgBouncer is not running, see the header: %v", err)
	}
	_ = probe.Close()
	ctx := context.Background()
	admin, err := database.Open(ctx, database.DefaultConfig(testdb.PostgresDSN(t)))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("godjango_test_pooler_%d", time.Now().UnixNano())
	if _, err := admin.Bun().ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Bun().ExecContext(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close()
	})
	parsed, err := url.Parse(pooler)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	db, err := database.Open(ctx, database.DefaultConfig(parsed.String()))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	configured, err := project.New(poolerSettings{}, auth.App, orgs.App)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := migrations.CollectForDialect(configured, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := runner.Status(ctx); err != nil {
		t.Errorf("migrationstatus: %v", err)
	}

	store := auth.NewBunStore(db, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()))
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	password := "correct horse battery"
	if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "first", Password: &password}); err != nil {
		t.Errorf("signup: %v", err)
	}
	if user, err := manager.Authenticate(ctx, "first", password); err != nil || user == nil {
		t.Errorf("login: %v, %v", user, err)
	}

	var mutex sync.Mutex
	failures, total := map[string]int{}, 0
	record := func(operation string, err error) {
		mutex.Lock()
		defer mutex.Unlock()
		total++
		if err != nil {
			failures[operation+": "+err.Error()]++
		}
	}
	var group sync.WaitGroup
	for worker := range 25 {
		group.Add(1)
		go func() {
			defer group.Done()
			for i := range 8 {
				username := fmt.Sprintf("user_%d_%d", worker, i)
				user := &auth.User{Username: username, PasswordHash: "!unusable", IsActive: true, DateJoined: time.Now()}
				record("signup", store.InsertUser(ctx, user))
				_, err := store.UserByUsername(ctx, "first")
				record("user lookup", err)
				record("session save", store.CreateSession(ctx, auth.StoredSession{Key: username, Data: []byte("x"), ExpiresAt: time.Now().Add(time.Hour)}))
				_, err = store.StoredSession(ctx, username)
				record("session load", err)
				later := time.Now().Add(time.Hour)
				record("session update", store.UpdateSession(ctx, auth.StoredSession{Key: username, Data: []byte("y"), ExpiresAt: later}))
				record("session extension", store.ExtendSession(ctx, username, later.Add(time.Hour)))
				record("session delete", store.DeleteSession(ctx, username))
				record("expired session", store.CreateSession(ctx, auth.StoredSession{Key: "expired_" + username, Data: []byte("x"), ExpiresAt: time.Now().Add(-time.Hour)}))
				_, err = store.DeleteExpiredSessions(ctx, time.Now())
				record("session sweep", err)
			}
		}()
	}
	group.Wait()
	failed, shown := 0, 0
	for message, count := range failures {
		failed += count
		if shown < 4 {
			t.Logf("%d x %.200s", count, message)
			shown++
		}
	}
	if failed > 0 {
		t.Errorf("%d of %d operations failed (%d distinct messages)", failed, total, len(failures))
	}
	// Every session was deleted, by name or by a sweep.
	var sessions int
	if err := db.Bun().NewRaw("SELECT count(*) FROM auth_sessions").Scan(ctx, &sessions); err != nil || sessions != 0 {
		t.Errorf("sessions left = %d, %v", sessions, err)
	}
}
