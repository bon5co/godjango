//go:build integration

package migrations_test

import (
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

// dataPostgres opens a new database that holds nothing yet.
func dataPostgres(t *testing.T) *database.DB {
	t.Helper()
	return testdb.Postgres(t, fixtureApp{name: "data", migrations: dataMigrations(
		"20260101000000_base", "SELECT 1;", "SELECT 1;",
	)})
}

// dataEmptyPostgres is dataPostgres without the record of the migration that
// testdb needs to apply.
func dataEmptyPostgres(t *testing.T) *database.DB {
	t.Helper()
	db := dataPostgres(t)
	if _, err := db.Bun().Exec("DROP TABLE godjango_migrations, godjango_migration_locks"); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestPostgresInterruptedRunCanBeRepeated(t *testing.T) {
	dataInterruptions(t, dataEmptyPostgres)
}

func TestPostgresHeldLockSaysHowToRemoveIt(t *testing.T) { dataHeldLock(t, dataEmptyPostgres) }

func TestPostgresRunsReportWhatWentThrough(t *testing.T) { dataReports(t, dataEmptyPostgres) }

func TestPostgresRollbackOfAnUnknownGroup(t *testing.T) { dataUnknownGroup(t, dataEmptyPostgres) }

func TestPostgresBookkeepingIsWhatBunWrites(t *testing.T) {
	dataBunCompatibility(t, dataEmptyPostgres)
}

// The record of a migration is written before its statements can change where
// an unqualified name leads.
func TestPostgresMigrationMayChangeTheSearchPathForItsTransaction(t *testing.T) {
	db := dataEmptyPostgres(t)
	runner := dataRunner(t, db, dataMigrations(dataFirst,
		"CREATE SCHEMA data_elsewhere; SET LOCAL search_path TO data_elsewhere; CREATE TABLE data_first (id int);",
		"SET LOCAL search_path TO data_elsewhere; DROP TABLE data_first; DROP SCHEMA data_elsewhere;",
	))
	if _, err := runner.Apply(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Rollback(t.Context(), "rollback-last-group"); err != nil {
		t.Fatal(err)
	}
}
