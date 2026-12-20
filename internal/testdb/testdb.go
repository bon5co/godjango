// Package testdb opens migrated, throwaway databases for the framework's own
// tests: a fresh SQLite file, or a fresh PostgreSQL database created off the
// server named by GODJANGO_TEST_DATABASE_URL and dropped when the test ends.
//
// It is internal because it is a test aid, not framework API. Every call
// returns a database nobody else is using, so tests run in parallel and need
// no cleanup of their own.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type settings struct{}

func (settings) Validate() error { return nil }

// SQLite opens a fresh SQLite database and applies every migration of apps.
func SQLite(t testing.TB, apps ...project.App) *database.DB {
	t.Helper()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "test.sqlite")
	db, err := database.Open(context.Background(), database.DefaultSQLiteConfig(dsn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	Migrate(t, db, apps...)
	return db
}

// PostgresDSN returns the server DSN integration tests run against and fails
// the test when it is not set, as every other integration test does.
func PostgresDSN(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv("GODJANGO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Fatal("GODJANGO_TEST_DATABASE_URL is required for integration tests")
	}
	return dsn
}

// Postgres creates a fresh database on the test server, opens it, applies
// every migration of apps, and drops the database when the test ends.
func Postgres(t testing.TB, apps ...project.App) *database.DB {
	t.Helper()
	ctx := context.Background()
	base := PostgresDSN(t)
	admin, err := database.Open(ctx, database.DefaultConfig(base))
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("godjango_test_%d", time.Now().UnixNano())
	if _, err := admin.Bun().ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	parsed, err := url.Parse(base)
	if err != nil {
		_ = admin.Close()
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	db, err := database.Open(ctx, database.DefaultConfig(parsed.String()))
	if err != nil {
		_, _ = admin.Bun().ExecContext(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_ = admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if _, err := admin.Bun().ExecContext(
			context.Background(),
			"DROP DATABASE "+name+" WITH (FORCE)",
		); err != nil {
			t.Error(err)
		}
		if err := admin.Close(); err != nil {
			t.Error(err)
		}
	})
	Migrate(t, db, apps...)
	return db
}

// Migrate applies every migration the apps own, in one group.
func Migrate(t testing.TB, db *database.DB, apps ...project.App) {
	t.Helper()
	runner := Runner(t, db, apps...)
	if _, err := runner.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Runner builds a migration runner for the apps without applying anything, for
// tests that apply or roll back in several steps.
func Runner(t testing.TB, db *database.DB, apps ...project.App) *migrations.Runner {
	t.Helper()
	configured, err := project.New(settings{}, apps...)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := migrations.CollectForDialect(configured, db.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		t.Fatal(err)
	}
	return runner
}
