package database

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sync"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// SQLite ends a transaction by itself when a write in it is interrupted, and on
// a few other errors: see "Response To Errors Within A Transaction" on
// https://sqlite.org/lang_transaction.html. database/sql does not learn of it,
// so the next statement would run outside any transaction and commit on its
// own. The connections of the driver are wrapped here: once SQLite has ended a
// transaction, every later statement of it fails, COMMIT included, until it is
// rolled back. Everything else is passed through to the driver.

type sqliteConnector struct{ driver.Connector }

func (c sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	whole, ok := conn.(sqliteDriverConnection)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("godjango database: unexpected SQLite connection %T", conn)
	}
	return &sqliteConnection{sqliteDriverConnection: whole}, nil
}

// sqliteDriverConnection is everything a connection of the driver does. The
// wrapper embeds it, so code that reaches the connection through Conn.Raw finds
// all of it.
type sqliteDriverConnection interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
	sqlite.FileControl
	sqlite.HookRegisterer
	// The driver embeds its mutex, which makes these methods of a connection.
	sync.Locker
	TryLock() bool
	ColumnInfo(query string) ([]sqlite.ColumnInfo, error)
	Deserialize(buf []byte) error
	IsReadOnly(schema string) (bool, error)
	NewBackup(dstURI string) (*sqlite.Backup, error)
	NewRestore(srcURI string) (*sqlite.Backup, error)
	Serialize() ([]byte, error)
	Status(op sqlite.DBStatusOp, reset bool) (current, high int, err error)
}

// sqliteConnection is used by one goroutine at a time, as database/sql uses
// every driver connection, so it has no lock.
type sqliteConnection struct {
	sqliteDriverConnection
	// transaction was begun through BeginTx and is neither committed nor rolled
	// back yet. It is nil outside one.
	transaction *sqliteTransaction
}

type sqliteTransaction struct {
	conn  *sqliteConnection
	inner driver.Tx
	// doubt is an error after which it is not known yet whether SQLite still
	// has the transaction.
	doubt error
	// ended is set once SQLite has ended the transaction. It is what every
	// later statement fails with.
	ended error
}

// admit returns nil when a statement may run now.
func (c *sqliteConnection) admit() error {
	transaction := c.transaction
	if transaction == nil {
		return nil
	}
	if transaction.doubt != nil {
		if err := c.look(); err != nil {
			return fmt.Errorf("godjango database: cannot tell whether SQLite still has the transaction: %w", err)
		}
	}
	return transaction.ended
}

// failed takes note of the error of a statement.
func (c *sqliteConnection) failed(err error) {
	transaction := c.transaction
	if err == nil || transaction == nil || transaction.ended != nil {
		return
	}
	if transaction.doubt == nil {
		transaction.doubt = err
	}
	_ = c.look() // without an answer the doubt stays for the next statement
}

// look asks SQLite whether it still has the transaction: BEGIN fails while
// there is one. When there is none, the one BEGIN has just started is rolled
// back at once. An interrupted connection that still has rows being read fails
// every statement, BEGIN too: then there is no answer yet, and look returns why.
func (c *sqliteConnection) look() error {
	ctx := context.Background()
	_, err := c.sqliteDriverConnection.ExecContext(ctx, "BEGIN", nil)
	var sqliteErr *sqlite.Error
	switch {
	case err == nil:
		_, _ = c.sqliteDriverConnection.ExecContext(ctx, "ROLLBACK", nil)
		// The first error is named but not wrapped: the statements that fail
		// from now on did not fail for that reason themselves.
		c.transaction.ended = fmt.Errorf(
			"godjango database: SQLite ended the transaction and nothing of it is committed, after the error: %v",
			c.transaction.doubt,
		)
	case !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlitelib.SQLITE_ERROR:
		return err
	}
	c.transaction.doubt = nil
	return nil
}

func (c *sqliteConnection) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	if err := c.admit(); err != nil {
		return nil, err
	}
	inner, err := c.sqliteDriverConnection.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	c.transaction = &sqliteTransaction{conn: c, inner: inner}
	return c.transaction, nil
}

func (c *sqliteConnection) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.admit(); err != nil {
		return nil, err
	}
	result, err := c.sqliteDriverConnection.ExecContext(ctx, query, args)
	c.failed(err)
	return result, err
}

func (c *sqliteConnection) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.admit(); err != nil {
		return nil, err
	}
	rows, err := c.sqliteDriverConnection.QueryContext(ctx, query, args)
	return c.rows(rows, err)
}

func (c *sqliteConnection) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.admit(); err != nil {
		return nil, err
	}
	statement, err := c.sqliteDriverConnection.PrepareContext(ctx, query)
	if err != nil {
		c.failed(err)
		return nil, err
	}
	whole, ok := statement.(sqliteDriverStatement)
	if !ok {
		_ = statement.Close()
		return nil, fmt.Errorf("godjango database: unexpected SQLite statement %T", statement)
	}
	return &sqliteStatement{sqliteDriverStatement: whole, conn: c}, nil
}

// Begin, Exec, Query and Prepare are the forms without a context, which code
// can call through Conn.Raw.
func (c *sqliteConnection) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *sqliteConnection) Exec(query string, args []driver.Value) (driver.Result, error) {
	return c.ExecContext(context.Background(), query, sqliteArguments(args))
}

func (c *sqliteConnection) Query(query string, args []driver.Value) (driver.Rows, error) {
	return c.QueryContext(context.Background(), query, sqliteArguments(args))
}

func (c *sqliteConnection) Prepare(query string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

func sqliteArguments(values []driver.Value) []driver.NamedValue {
	named := make([]driver.NamedValue, len(values))
	for i, value := range values {
		named[i] = driver.NamedValue{Ordinal: i + 1, Value: value}
	}
	return named
}

func (t *sqliteTransaction) Commit() error {
	err := t.conn.admit()
	t.conn.transaction = nil
	if err != nil {
		// database/sql is done with the transaction whatever Commit returns.
		_ = t.inner.Rollback()
		return err
	}
	return t.inner.Commit()
}

// Rollback succeeds also when SQLite has rolled the transaction back already.
func (t *sqliteTransaction) Rollback() error {
	_ = t.conn.admit() // settles a doubt, which decides what an error here means
	t.conn.transaction = nil
	err := t.inner.Rollback()
	if t.ended != nil {
		return nil
	}
	return err
}

type sqliteDriverStatement interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type sqliteStatement struct {
	sqliteDriverStatement
	conn *sqliteConnection
}

func (s *sqliteStatement) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.conn.admit(); err != nil {
		return nil, err
	}
	result, err := s.sqliteDriverStatement.ExecContext(ctx, args)
	s.conn.failed(err)
	return result, err
}

func (s *sqliteStatement) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.conn.admit(); err != nil {
		return nil, err
	}
	rows, err := s.sqliteDriverStatement.QueryContext(ctx, args)
	return s.conn.rows(rows, err)
}

func (s *sqliteStatement) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), sqliteArguments(args))
}

func (s *sqliteStatement) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), sqliteArguments(args))
}

type sqliteDriverRows interface {
	driver.Rows
	driver.RowsColumnTypeDatabaseTypeName
	driver.RowsColumnTypeLength
	driver.RowsColumnTypeNullable
	driver.RowsColumnTypePrecisionScale
	driver.RowsColumnTypeScanType
}

// sqliteRows watches the rows of a query, because a statement that writes can
// still fail while they are read.
type sqliteRows struct {
	sqliteDriverRows
	conn *sqliteConnection
}

func (c *sqliteConnection) rows(rows driver.Rows, err error) (driver.Rows, error) {
	if err != nil {
		c.failed(err)
		return nil, err
	}
	whole, ok := rows.(sqliteDriverRows)
	if !ok {
		_ = rows.Close()
		return nil, fmt.Errorf("godjango database: unexpected SQLite rows %T", rows)
	}
	return &sqliteRows{sqliteDriverRows: whole, conn: c}, nil
}

func (r *sqliteRows) Next(values []driver.Value) error {
	err := r.sqliteDriverRows.Next(values)
	if err != io.EOF {
		r.conn.failed(err)
	}
	return err
}

func (r *sqliteRows) Close() error {
	err := r.sqliteDriverRows.Close()
	r.conn.failed(err)
	return err
}
