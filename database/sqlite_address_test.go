package database_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
)

func dataOpenSQLite(t *testing.T, address string, change ...func(*database.Config)) *database.DB {
	t.Helper()
	config := database.DefaultSQLiteConfig(address)
	for _, apply := range change {
		apply(&config)
	}
	db, err := database.Open(context.Background(), config)
	if err != nil {
		t.Fatalf("Open(%q): %v", address, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func dataExec(t *testing.T, db *database.DB, statement string) {
	t.Helper()
	if _, err := db.Bun().ExecContext(context.Background(), statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func dataCount(t *testing.T, db *database.DB, query string) int {
	t.Helper()
	var count int
	if err := db.Bun().QueryRowContext(context.Background(), query).Scan(&count); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return count
}

func TestSQLiteAddressForms(t *testing.T) {
	for _, test := range []struct{ name, prefix, file, suffix string }{
		{"plain", "sqlite:", "app.sqlite", ""},
		{"question mark in the name", "sqlite:", "a?b.sqlite", ""},
		{"question mark and options", "sqlite:", "a?b.sqlite", "?_txlock=deferred"},
		{"not a list of options", "sqlite:", "app?final", ""},
		{"URL spelling", "sqlite://", "app.sqlite", ""},
		{"URI", "sqlite:file:", "app.sqlite", "?mode=rwc#part"},
		{"URI without the scheme", "file:", "app.sqlite", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			// t.TempDir is made of the test names, which hold no "?" or "#".
			path := filepath.Join(directory, test.file)
			db := dataOpenSQLite(t, test.prefix+path+test.suffix)
			dataExec(t, db, "CREATE TABLE marker (id integer)")
			if _, err := os.Stat(path); err != nil {
				entries, _ := os.ReadDir(directory)
				t.Errorf("%s was not opened; the directory holds %v", test.file, entries)
			}
			if got := dataCount(t, db, "PRAGMA foreign_keys"); got != 1 {
				t.Errorf("foreign_keys = %d", got)
			}
		})
	}
}

func TestSQLiteURIFollowsSQLitesRules(t *testing.T) {
	directory := t.TempDir()
	// "%23" in a URI is "#"; in a plain address it is three characters.
	for prefix, file := range map[string]string{"sqlite:file:": "a#b", "sqlite:": "a%23b"} {
		db := dataOpenSQLite(t, prefix+filepath.Join(directory, "a%23b"))
		dataExec(t, db, "CREATE TABLE marker (id integer)")
		if _, err := os.Stat(filepath.Join(directory, file)); err != nil {
			t.Errorf("%sa%%23b did not open %s", prefix, file)
		}
	}
}

func TestSQLiteTransactionTakesTheWriteLockWhenItBegins(t *testing.T) {
	t.Run("where no write lock can be taken", dataTransactionsWithoutTheWriteLock)

	ctx := context.Background()
	for _, test := range []struct {
		name, options string
		tx            *sql.TxOptions
		locked        bool
	}{
		{name: "default", locked: true},
		{name: "other options", options: "?_time_format=sqlite", locked: true},
		{name: "the address chooses deferred", options: "?_txlock=deferred"},
		{name: "the address chooses immediate", options: "?_txlock=immediate", locked: true},
		{name: "read-only transaction", tx: &sql.TxOptions{ReadOnly: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app.sqlite")
			first := dataOpenSQLite(t, "sqlite:"+path+test.options)
			dataExec(t, first, "CREATE TABLE notes (id integer)")
			second := dataOpenSQLite(t, "sqlite:"+path)
			// Asking without waiting tells whether the lock is taken.
			dataExec(t, second, "PRAGMA busy_timeout = 0")

			tx, err := first.Bun().BeginTx(ctx, test.tx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			_, err = second.Bun().ExecContext(ctx, "INSERT INTO notes VALUES (1)")
			if locked := err != nil && strings.Contains(err.Error(), "SQLITE_BUSY"); locked != test.locked {
				t.Errorf("another writer got %v, want locked = %v", err, test.locked)
			}
		})
	}
}

// dataTransactionsWithoutTheWriteLock covers the handles that cannot take the
// write lock when a transaction begins, and must still be able to use them.
func dataTransactionsWithoutTheWriteLock(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.sqlite")
	writer := dataOpenSQLite(t, "sqlite:"+path)
	dataExec(t, writer, "CREATE TABLE notes (id integer)")
	for _, address := range []string{
		"sqlite:" + path + "?_query_only=true",
		"sqlite:" + path + "?_pragma=query_only(1)",
		"sqlite:file:" + path + "?mode=ro",
	} {
		reader := dataOpenSQLite(t, address)
		tx, err := reader.Bun().BeginTx(ctx, nil)
		if err != nil {
			t.Errorf("%s: BeginTx: %v", address, err)
			continue
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM notes").Scan(&count); err != nil {
			t.Errorf("%s: %v", address, err)
		}
		_ = tx.Rollback()
		if _, err := reader.Bun().ExecContext(ctx, "INSERT INTO notes VALUES (1)"); err == nil {
			t.Errorf("%s: a write succeeded", address)
		}
	}

	// A shared cache answers a second writer with "locked" instead of waiting,
	// so beginning must not ask for the lock while another connection has it.
	shared := dataOpenSQLite(t, "sqlite:file:datatwowriters?mode=memory&cache=shared", func(config *database.Config) {
		config.MaxOpenConns = 2
	})
	dataExec(t, shared, "CREATE TABLE notes (id integer)")
	first, err := shared.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Rollback() }()
	if _, err := first.ExecContext(ctx, "INSERT INTO notes VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	second, err := shared.Bun().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("a second transaction on a shared cache: %v", err)
	}
	_ = second.Rollback()
}

func TestSQLiteMemoryDatabaseKeepsItsDataWhateverThePoolSettings(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		address     string
		connections int
	}{
		{"sqlite::memory:", 1},
		{"sqlite:file::memory:", 1},
		{"sqlite:datamemory?mode=memory", 1},
		{"file:datamemoryuri?mode=memory", 1},
		{"sqlite:file:datashared?mode=memory&cache=shared", 4},
		{"sqlite:datasharedplain?mode=memory&cache=shared", 4},
	} {
		t.Run(test.address, func(t *testing.T) {
			db := dataOpenSQLite(t, test.address, func(config *database.Config) {
				config.MaxOpenConns = 4
				config.ConnMaxIdleTime = time.Nanosecond
				config.ConnMaxLifetime = time.Nanosecond
			})
			dataExec(t, db, "CREATE TABLE notes (id integer)")
			for range 3 {
				dataExec(t, db, "INSERT INTO notes VALUES (1)")
			}
			if got := db.Bun().Stats().MaxOpenConnections; got != test.connections {
				t.Fatalf("MaxOpenConnections = %d, want %d", got, test.connections)
			}
			// Every connection the handle may have sees the same data.
			var open []*sql.Conn
			for range test.connections {
				conn, err := db.Bun().DB.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				open = append(open, conn)
				var count int
				if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM notes").Scan(&count); err != nil || count != 3 {
					t.Errorf("connection %d: count = %d, %v", len(open), count, err)
				}
			}
			for _, conn := range open {
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
			}
			stats := db.Bun().Stats()
			if closed := stats.MaxIdleClosed + stats.MaxIdleTimeClosed + stats.MaxLifetimeClosed; closed != 0 {
				t.Errorf("%d connections were closed: %+v", closed, stats)
			}
		})
	}

	t.Run("a file keeps the configured lifetime", func(t *testing.T) {
		db := dataOpenSQLite(t, "sqlite:"+filepath.Join(t.TempDir(), "app.sqlite"), func(config *database.Config) {
			config.ConnMaxLifetime = time.Nanosecond
		})
		for range 3 {
			dataExec(t, db, "SELECT 1")
		}
		if db.Bun().Stats().MaxLifetimeClosed == 0 {
			t.Error("no connection was closed at the end of its lifetime")
		}
	})
}

// dataHoldNewFile takes the write lock of a database file that is not in WAL
// mode yet, which SQLite answers with "busy" without waiting.
func dataHoldNewFile(t *testing.T, path string) (release func()) {
	t.Helper()
	ctx := context.Background()
	holder, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	holder.SetMaxOpenConns(1)
	for _, statement := range []string{"CREATE TABLE held (id integer)", "BEGIN IMMEDIATE"} {
		if _, err := holder.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		if _, err := holder.ExecContext(ctx, "COMMIT"); err != nil {
			t.Error(err)
		}
	}
}

func TestSQLiteOpenWaitsOutABusyDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sqlite")
	release := dataHoldNewFile(t, path)
	config := database.DefaultSQLiteConfig("sqlite:" + path)

	t.Run("until the ping timeout", func(t *testing.T) {
		config := config
		config.PingTimeout = 300 * time.Millisecond
		started := time.Now()
		db, err := database.Open(context.Background(), config)
		if err == nil {
			_ = db.Close()
			t.Fatal("Open succeeded while the file was held")
		}
		if !errors.Is(err, database.ErrConnect) {
			t.Errorf("Open = %v, want ErrConnect", err)
		}
		if waited := time.Since(started); waited < config.PingTimeout {
			t.Errorf("Open gave up after %v, before the %v it has", waited, config.PingTimeout)
		}
	})

	t.Run("until the caller gives up", func(t *testing.T) {
		config := config
		config.PingTimeout = time.Hour
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if db, err := database.Open(ctx, config); err == nil {
			_ = db.Close()
			t.Fatal("Open succeeded while the file was held")
		}
	})

	t.Run("until the database is free", func(t *testing.T) {
		config := config
		config.PingTimeout = time.Minute
		timer := time.AfterFunc(100*time.Millisecond, release)
		defer timer.Stop()
		db, err := database.Open(context.Background(), config)
		if err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	})
}
