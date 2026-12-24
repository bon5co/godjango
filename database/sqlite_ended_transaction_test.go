package database_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/uptrace/bun"
	"modernc.org/sqlite"
)

// intactCancel is what the SQL function intact_cancel calls. The function runs
// on the goroutine of the statement, so a context ends while SQLite is inside
// the statement, whatever the speed of the machine.
var intactCancel context.CancelFunc

func init() {
	sqlite.MustRegisterScalarFunction("intact_cancel", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		intactCancel()
		return int64(0), nil
	})
}

// The recursion has no end, so only an interruption ends these statements.
const (
	intactEndless       = "WITH RECURSIVE c(x) AS (SELECT intact_cancel() UNION ALL SELECT x+1 FROM c) SELECT count(*) FROM c"
	intactEndlessInsert = "INSERT INTO a " + intactEndless
)

const intactEnded = "SQLite ended the transaction"

type intactQuerier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	PrepareContext(context.Context, string) (*sql.Stmt, error)
}

// intactInterrupted runs a statement under a context that ends while it runs.
func intactInterrupted(t *testing.T, tx intactQuerier, statement string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	intactCancel = cancel
	if _, err := tx.ExecContext(ctx, statement); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted statement = %v, want context.Canceled", err)
	}
}

// intactDatabase has a table a that holds nothing, a table u that holds a 1 and
// refuses another one, and a table r whose rows end or abort what inserts them.
func intactDatabase(t *testing.T, address string) *database.DB {
	t.Helper()
	db := dataOpenSQLite(t, address)
	for _, statement := range []string{
		"CREATE TABLE a (x integer)",
		"CREATE TABLE u (x integer UNIQUE)",
		"INSERT INTO u VALUES (1)",
		"CREATE TABLE r (x integer)",
		"CREATE TRIGGER r_ends BEFORE INSERT ON r WHEN new.x = 1 BEGIN SELECT RAISE(ROLLBACK, 'ended by a trigger'); END",
		"CREATE TRIGGER r_aborts BEFORE INSERT ON r WHEN new.x = 2 BEGIN SELECT RAISE(ABORT, 'aborted by a trigger'); END",
	} {
		dataExec(t, db, statement)
	}
	return db
}

func intactFile(t *testing.T) *database.DB {
	t.Helper()
	return intactDatabase(t, "sqlite:"+filepath.Join(t.TempDir(), "app.sqlite"))
}

// intactValues are the rows of table a.
func intactValues(t *testing.T, db *database.DB) []int {
	t.Helper()
	var values []int
	if err := db.Bun().NewRaw("SELECT x FROM a ORDER BY x").Scan(context.Background(), &values); err != nil {
		t.Fatal(err)
	}
	return values
}

func intactWant(t *testing.T, db *database.DB, want ...int) {
	t.Helper()
	if got := intactValues(t, db); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v, want %v", got, want)
	}
}

// intactRefused checks that nothing runs in a transaction that has ended.
func intactRefused(t *testing.T, tx intactQuerier, firstError string) {
	t.Helper()
	ctx := context.Background()
	check := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), intactEnded) || !strings.Contains(err.Error(), firstError) {
			t.Errorf("%s in an ended transaction = %v, want %q naming %q", what, err, intactEnded, firstError)
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (2)")
	check("a write", err)
	rows, err := tx.QueryContext(ctx, "SELECT x FROM a")
	if err == nil {
		_ = rows.Close()
	}
	check("a query", err)
	statement, err := tx.PrepareContext(ctx, "INSERT INTO a VALUES (3)")
	if err == nil {
		_ = statement.Close()
	}
	check("preparing", err)
	_, err = tx.ExecContext(ctx, "SAVEPOINT intact")
	check("a savepoint", err)
}

// intactUsable checks that the one connection serves the next transaction.
func intactUsable(t *testing.T, db *database.DB, before ...int) {
	t.Helper()
	intactWant(t, db, before...)
	if err := database.RunInTx(context.Background(), db, func(ctx context.Context, tx bun.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (7)")
		return err
	}); err != nil {
		t.Fatalf("the next transaction: %v", err)
	}
	intactWant(t, db, append(before, 7)...)
}

// intactEndings are the ways a statement ends the transaction it runs in.
var intactEndings = map[string]struct {
	end        func(t *testing.T, tx bun.Tx)
	firstError string
}{
	"an interrupted write": {
		end:        func(t *testing.T, tx bun.Tx) { intactInterrupted(t, tx.Tx, intactEndlessInsert) },
		firstError: "context canceled",
	},
	"an interrupted query that writes": {
		end: func(t *testing.T, tx bun.Tx) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			intactCancel = cancel
			rows, err := tx.Tx.QueryContext(ctx, intactEndlessInsert+" RETURNING x")
			if err == nil {
				_ = rows.Close()
				t.Fatal("the query was not interrupted")
			}
		},
		firstError: "context canceled",
	},
	"OR ROLLBACK": {
		end: func(t *testing.T, tx bun.Tx) {
			if _, err := tx.Tx.ExecContext(context.Background(), "INSERT OR ROLLBACK INTO u VALUES (1)"); err == nil {
				t.Fatal("the duplicate was accepted")
			}
		},
		firstError: "UNIQUE constraint failed",
	},
	"OR ROLLBACK through a query": {
		end: func(t *testing.T, tx bun.Tx) {
			var x int
			err := tx.Tx.QueryRowContext(context.Background(), "INSERT OR ROLLBACK INTO u VALUES (1) RETURNING x").Scan(&x)
			if err == nil {
				t.Fatal("the duplicate was accepted")
			}
		},
		firstError: "UNIQUE constraint failed",
	},
	"a trigger that rolls back": {
		end: func(t *testing.T, tx bun.Tx) {
			if _, err := tx.Tx.ExecContext(context.Background(), "INSERT INTO r VALUES (1)"); err == nil {
				t.Fatal("the trigger accepted the row")
			}
		},
		firstError: "ended by a trigger",
	},
	"a later statement of a script": {
		end: func(t *testing.T, tx bun.Tx) {
			_, err := tx.Tx.ExecContext(context.Background(), "INSERT INTO a VALUES (4); INSERT INTO r VALUES (1); INSERT INTO a VALUES (5)")
			if err == nil {
				t.Fatal("the trigger accepted the row")
			}
		},
		firstError: "ended by a trigger",
	},
	"a prepared statement that writes": {
		end: func(t *testing.T, tx bun.Tx) {
			statement, err := tx.Tx.PrepareContext(context.Background(), "INSERT INTO r VALUES (?)")
			if err != nil {
				t.Fatal(err)
			}
			defer statement.Close()
			if _, err := statement.ExecContext(context.Background(), 1); err == nil {
				t.Fatal("the trigger accepted the row")
			}
		},
		firstError: "ended by a trigger",
	},
	"a prepared statement that queries": {
		end: func(t *testing.T, tx bun.Tx) {
			statement, err := tx.Tx.PrepareContext(context.Background(), "INSERT INTO r VALUES (?) RETURNING x")
			if err != nil {
				t.Fatal(err)
			}
			defer statement.Close()
			var x int
			if err := statement.QueryRowContext(context.Background(), 1).Scan(&x); err == nil {
				t.Fatal("the trigger accepted the row")
			}
		},
		firstError: "ended by a trigger",
	},
}

func TestSQLiteEndedTransactionRunsAndCommitsNothing(t *testing.T) {
	for name, test := range intactEndings {
		t.Run(name, func(t *testing.T) {
			db := intactFile(t)
			err := database.RunInTx(context.Background(), db, func(ctx context.Context, tx bun.Tx) error {
				if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (1)"); err != nil {
					return err
				}
				test.end(t, tx)
				intactRefused(t, tx.Tx, test.firstError)
				return nil // goes on to COMMIT
			})
			if err == nil || !strings.Contains(err.Error(), intactEnded) || !strings.Contains(err.Error(), test.firstError) {
				t.Errorf("RunInTx = %v, want %q naming %q", err, intactEnded, test.firstError)
			}
			intactUsable(t, db)
		})
	}
}

func TestSQLiteEndedTransactionRollsBackWithoutError(t *testing.T) {
	for name, test := range intactEndings {
		t.Run(name, func(t *testing.T) {
			db := intactFile(t)
			tx, err := db.Bun().BeginTx(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			test.end(t, tx)
			if err := tx.Rollback(); err != nil {
				t.Errorf("Rollback = %v", err)
			}
			intactUsable(t, db)
		})
	}
}

// The next statement after the one that ended the transaction comes from the
// same caller, who never saw an error if the statement's was dropped.
func TestSQLiteEndedTransactionKeepsItsFirstError(t *testing.T) {
	db := intactFile(t)
	tx, err := db.Bun().BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	intactInterrupted(t, tx.Tx, intactEndlessInsert)
	for range 2 {
		_, err := tx.ExecContext(context.Background(), "INSERT INTO r VALUES (1)")
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Errorf("a later statement = %v, want the first error named", err)
		}
		// It did not fail because a context of its own ended.
		if errors.Is(err, context.Canceled) {
			t.Errorf("a later statement wraps the first error: %v", err)
		}
	}
}

func TestSQLiteEndedTransactionRefusesStatementsPreparedBefore(t *testing.T) {
	db := intactFile(t)
	ctx := context.Background()
	pool, err := db.Bun().DB.PrepareContext(ctx, "INSERT INTO a VALUES (?)")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := db.Bun().DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	own, err := tx.PrepareContext(ctx, "SELECT x FROM a WHERE x = ?")
	if err != nil {
		t.Fatal(err)
	}
	intactInterrupted(t, tx, intactEndlessInsert)
	if _, err := tx.StmtContext(ctx, pool).ExecContext(ctx, 1); err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("a statement of the pool = %v, want %q", err, intactEnded)
	}
	rows, err := own.QueryContext(ctx, 1)
	if err == nil {
		_ = rows.Close()
	}
	if err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("a statement of the transaction = %v, want %q", err, intactEnded)
	}
	if err := tx.Rollback(); err != nil {
		t.Errorf("Rollback = %v", err)
	}
	// The statement of the pool works again outside the transaction.
	if _, err := pool.ExecContext(ctx, 8); err != nil {
		t.Errorf("after the transaction: %v", err)
	}
	intactWant(t, db, 8)
}

func TestSQLiteSavepointInAnEndedTransaction(t *testing.T) {
	db := intactFile(t)
	err := database.RunInTx(context.Background(), db, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (1)"); err != nil {
			return err
		}
		if err := tx.RunInTx(ctx, nil, func(_ context.Context, savepoint bun.Tx) error {
			intactInterrupted(t, savepoint.Tx, intactEndlessInsert)
			return context.Canceled
		}); !errors.Is(err, context.Canceled) {
			t.Errorf("the savepoint = %v, want the error of its function", err)
		}
		called := false
		err := tx.RunInTx(ctx, nil, func(context.Context, bun.Tx) error {
			called = true
			return nil
		})
		if called || err == nil || !strings.Contains(err.Error(), intactEnded) {
			t.Errorf("the next savepoint = %v, function called: %t", err, called)
		}
		intactRefused(t, tx.Tx, "context canceled")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("RunInTx = %v, want %q", err, intactEnded)
	}
	intactUsable(t, db)
}

// The connection of an in-memory database is the database, so it has to serve
// on with what was committed before.
func TestSQLiteEndedTransactionKeepsAMemoryDatabase(t *testing.T) {
	db := intactDatabase(t, "sqlite::memory:")
	dataExec(t, db, "INSERT INTO a VALUES (1)")
	err := database.RunInTx(context.Background(), db, func(ctx context.Context, tx bun.Tx) error {
		intactInterrupted(t, tx.Tx, intactEndlessInsert)
		_, _ = tx.ExecContext(ctx, "INSERT INTO a VALUES (2)")
		return nil
	})
	if err == nil {
		t.Error("RunInTx committed")
	}
	intactUsable(t, db, 1)
}

// While rows are read, an interrupted connection runs nothing at all, so what
// became of the transaction shows only once they are closed.
func TestSQLiteTransactionEndedWhileRowsAreRead(t *testing.T) {
	db := intactFile(t)
	ctx := context.Background()
	err := database.RunInTx(ctx, db, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (1), (2)"); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, "SELECT x FROM a")
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
		intactInterrupted(t, tx.Tx, intactEndlessInsert)
		if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (3)"); err == nil {
			t.Error("a write ran while the rows were open")
		}
		if err := rows.Close(); err != nil {
			t.Log(err)
		}
		intactRefused(t, tx.Tx, "context canceled")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("RunInTx = %v, want %q", err, intactEnded)
	}
	intactUsable(t, db)
}

// A statement that writes and returns rows is still writing while they are
// read: an interruption then ends the transaction from Rows.Next.
func TestSQLiteTransactionEndedByReadingTheRowsOfAWrite(t *testing.T) {
	db := intactFile(t)
	ctx := context.Background()
	err := database.RunInTx(ctx, db, func(ctx context.Context, tx bun.Tx) error {
		rows, err := tx.QueryContext(ctx, "INSERT INTO a VALUES (1), (2), (3) RETURNING x")
		if err != nil {
			return err
		}
		defer rows.Close()
		if !rows.Next() {
			t.Fatal(rows.Err())
		}
		// Interrupting a query alone leaves the transaction as it is.
		intactInterrupted(t, tx.Tx, intactEndless)
		for rows.Next() {
		}
		if rows.Err() == nil {
			t.Fatal("the rows were read to the end")
		}
		intactRefused(t, tx.Tx, "context canceled")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("RunInTx = %v, want %q", err, intactEnded)
	}
	intactUsable(t, db)
}

// What leaves the transaction with SQLite leaves it usable.
func TestSQLiteTransactionGoesOnAfterOtherErrors(t *testing.T) {
	refused := func(statement string) func(*testing.T, bun.Tx) {
		return func(t *testing.T, tx bun.Tx) {
			if _, err := tx.ExecContext(context.Background(), statement); err == nil {
				t.Fatalf("%s: no error", statement)
			}
		}
	}
	for name, fail := range map[string]func(*testing.T, bun.Tx){
		"a constraint violation":    refused("INSERT INTO u VALUES (1)"),
		"a trigger that aborts":     refused("INSERT INTO r VALUES (2)"),
		"a statement with no sense": refused("INSERT INTO nowhere VALUES (1)"),
		"an interrupted query": func(t *testing.T, tx bun.Tx) {
			intactInterrupted(t, tx.Tx, intactEndless)
		},
		"a context that ended before the statement": func(t *testing.T, tx bun.Tx) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (9)"); !errors.Is(err, context.Canceled) {
				t.Fatalf("a statement under an ended context = %v", err)
			}
		},
		"a context that ends while rows are read": func(t *testing.T, tx bun.Tx) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rows, err := tx.QueryContext(ctx, "SELECT x FROM u UNION ALL SELECT x FROM u")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatal(rows.Err())
			}
			cancel()
		},
		"an interrupted query while rows are read": func(t *testing.T, tx bun.Tx) {
			rows, err := tx.QueryContext(context.Background(), "SELECT x FROM u UNION ALL SELECT x FROM u")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatal(rows.Err())
			}
			intactInterrupted(t, tx.Tx, intactEndless)
		},
		"a savepoint that is rolled back": func(t *testing.T, tx bun.Tx) {
			err := tx.RunInTx(context.Background(), nil, func(ctx context.Context, savepoint bun.Tx) error {
				if _, err := savepoint.ExecContext(ctx, "INSERT INTO a VALUES (9)"); err != nil {
					return err
				}
				_, err := savepoint.ExecContext(ctx, "INSERT INTO u VALUES (1)")
				return err
			})
			if err == nil {
				t.Fatal("the duplicate was accepted")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := intactFile(t)
			if err := database.RunInTx(context.Background(), db, func(ctx context.Context, tx bun.Tx) error {
				if _, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (1)"); err != nil {
					return err
				}
				fail(t, tx)
				_, err := tx.ExecContext(ctx, "INSERT INTO a VALUES (2)")
				return err
			}); err != nil {
				t.Fatalf("RunInTx = %v", err)
			}
			intactWant(t, db, 1, 2)
		})
	}
}

// Outside a transaction there is nothing to end.
func TestSQLiteInterruptedStatementOutsideATransaction(t *testing.T) {
	db := intactFile(t)
	conn, err := db.Bun().DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	intactInterrupted(t, conn, intactEndlessInsert)
	if _, err := conn.ExecContext(context.Background(), "INSERT INTO a VALUES (1)"); err != nil {
		t.Errorf("the next statement: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	intactWant(t, db, 1)
}

func TestSQLiteConnectionRefusesASecondTransactionOverAnEndedOne(t *testing.T) {
	db := intactFile(t)
	ctx := context.Background()
	conn, err := db.Bun().DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	first, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	intactInterrupted(t, first, intactEndlessInsert)
	if second, err := conn.BeginTx(ctx, nil); err == nil {
		_ = second.Rollback()
		t.Error("a second transaction began while the first one had not finished")
	}
	if err := first.Commit(); err == nil || !strings.Contains(err.Error(), intactEnded) {
		t.Errorf("Commit = %v, want %q", err, intactEnded)
	}
	second, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.Commit(); err != nil {
		t.Errorf("the next transaction: %v", err)
	}
}

// Code that reaches the driver's connection through Conn.Raw, the older forms
// without a context included, is held to the same rule.
func TestSQLiteRawConnectionUseInAnEndedTransaction(t *testing.T) {
	db := intactFile(t)
	conn, err := db.Bun().DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Raw(func(raw any) error {
		connection := raw.(driver.Conn)
		//nolint:staticcheck // the older forms are what is tested
		tx, err := connection.Begin()
		if err != nil {
			return err
		}
		exec := raw.(driver.Execer).Exec
		if _, err := exec("INSERT OR ROLLBACK INTO u VALUES (?)", []driver.Value{int64(1)}); err == nil {
			t.Error("the duplicate was accepted")
		}
		if _, err := exec("INSERT INTO a VALUES (2)", nil); err == nil || !strings.Contains(err.Error(), intactEnded) {
			t.Errorf("Exec = %v, want %q", err, intactEnded)
		}
		if _, err := raw.(driver.Queryer).Query("SELECT 1", nil); err == nil || !strings.Contains(err.Error(), intactEnded) {
			t.Errorf("Query = %v, want %q", err, intactEnded)
		}
		if _, err := connection.Prepare("SELECT 1"); err == nil || !strings.Contains(err.Error(), intactEnded) {
			t.Errorf("Prepare = %v, want %q", err, intactEnded)
		}
		return tx.Rollback()
	}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	intactWant(t, db)
}

// intactMethods are the exported methods of what Conn.Raw, or a call on it,
// hands out.
func intactMethods(t *testing.T, db *sql.DB) map[string]map[string]bool {
	t.Helper()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	methods := map[string]map[string]bool{}
	add := func(of string, value any) {
		methods[of] = map[string]bool{}
		for i, kind := 0, reflect.TypeOf(value); i < kind.NumMethod(); i++ {
			methods[of][kind.Method(i).Name] = true
		}
	}
	if err := conn.Raw(func(raw any) error {
		ctx := context.Background()
		add("connection", raw)
		statement, err := raw.(driver.ConnPrepareContext).PrepareContext(ctx, "SELECT 1")
		if err != nil {
			return err
		}
		defer statement.Close()
		add("statement", statement)
		rows, err := raw.(driver.QueryerContext).QueryContext(ctx, "SELECT 1", nil)
		if err != nil {
			return err
		}
		add("rows", rows)
		return rows.Close()
	}); err != nil {
		t.Fatal(err)
	}
	return methods
}

// The handle adds to the driver's connections and takes nothing away.
func TestSQLiteHandleKeepsEveryMethodOfTheDriver(t *testing.T) {
	plain, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	db := intactFile(t)
	got := intactMethods(t, db.Bun().DB)
	for of, methods := range intactMethods(t, plain) {
		for method := range methods {
			if !got[of][method] {
				t.Errorf("the %s has no %s", of, method)
			}
		}
	}
	if db.Bun().DB.Driver() != plain.Driver() {
		t.Error("the handle reports another driver")
	}
}

func TestSQLiteRawBadConnectionIsDiscarded(t *testing.T) {
	db := intactFile(t)
	conn, err := db.Bun().DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("Raw = %v", err)
	}
	_ = conn.Close()
	if open := db.Bun().Stats().OpenConnections; open != 0 {
		t.Errorf("%d connections are open", open)
	}
	intactUsable(t, db)
}
