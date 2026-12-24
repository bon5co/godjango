// Package database owns GoDjangGo's Bun, PostgreSQL, and SQLite connections.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bon5co/godjango/internal/sqliteaddress"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

var (
	ErrInvalidConfig = errors.New("godjango database: invalid configuration")
	ErrConnect       = errors.New("godjango database: connect")
)

type Config struct {
	Driver          string
	DSN             string
	MaxOpenConns    int
	ConnMaxIdleTime time.Duration
	ConnMaxLifetime time.Duration
	PingTimeout     time.Duration
}

func DefaultConfig(dsn string) Config {
	return Config{
		Driver:          "postgres",
		DSN:             dsn,
		MaxOpenConns:    25,
		ConnMaxIdleTime: 30 * time.Second,
		ConnMaxLifetime: 30 * time.Minute,
		PingTimeout:     5 * time.Second,
	}
}

// DefaultSQLiteConfig is DefaultConfig for SQLite, with one connection. The
// address is "sqlite:PATH", where PATH is the name of the file as it is, with
// options of the driver optionally after a "?", or a "file:" URI.
func DefaultSQLiteConfig(dsn string) Config {
	config := DefaultConfig(dsn)
	config.Driver = "sqlite"
	config.MaxOpenConns = 1
	return config
}

type DB struct {
	bun       *bun.DB
	pool      *pgxpool.Pool
	dialect   string
	closeOnce sync.Once
	closeErr  error
}

func Open(ctx context.Context, config Config) (*DB, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validate(config); err != nil {
		return nil, err
	}
	if config.Driver == "sqlite" {
		return openSQLite(ctx, config)
	}

	poolConfig, err := pgxpool.ParseConfig(config.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid DSN", ErrConnect)
	}
	poolConfig.MaxConns = int32(config.MaxOpenConns)
	poolConfig.MaxConnIdleTime = config.ConnMaxIdleTime
	poolConfig.MaxConnLifetime = config.ConnMaxLifetime
	poolConfig.HealthCheckPeriod = config.ConnMaxIdleTime
	poolConfig.PingTimeout = config.PingTimeout
	// pgx takes default_query_exec_mode out of the parameters it hands over, so
	// the address is read once more to see whether it names one.
	address, err := pgconn.ParseConfig(config.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid DSN", ErrConnect)
	}
	if _, named := address.RuntimeParams["default_query_exec_mode"]; !named {
		// Cached prepared statements do not work behind a transaction pooler,
		// and Bun writes the values into the SQL, so they gain nothing here.
		poolConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
		poolConfig.AfterConnect = scanTimestampsAsLocal
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConnect, err)
	}
	bunDB := bun.NewDB(
		stdlib.OpenDBFromPool(pool),
		postgresDialect{pgdialect.New()},
	)

	pingCtx, cancel := context.WithTimeout(ctx, config.PingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		_ = bunDB.Close()
		pool.Close()
		return nil, fmt.Errorf("%w: %w", ErrConnect, err)
	}
	return &DB{bun: bunDB, pool: pool, dialect: "postgres"}, nil
}

// scanTimestampsAsLocal keeps timestamptz values in time.Local. Exec mode reads
// results as text, which carries the offset of the session's time zone, while
// the modes with binary results give local time.
func scanTimestampsAsLocal(_ context.Context, conn *pgx.Conn) error {
	types := conn.TypeMap()
	timestamp := &pgtype.Type{
		Name:  "timestamptz",
		OID:   pgtype.TimestamptzOID,
		Codec: &pgtype.TimestamptzCodec{ScanLocation: time.Local},
	}
	types.RegisterType(timestamp)
	types.RegisterType(&pgtype.Type{
		Name: "_timestamptz", OID: pgtype.TimestamptzArrayOID,
		Codec: &pgtype.ArrayCodec{ElementType: timestamp},
	})
	span := &pgtype.Type{
		Name: "tstzrange", OID: pgtype.TstzrangeOID,
		Codec: &pgtype.RangeCodec{ElementType: timestamp},
	}
	types.RegisterType(span)
	types.RegisterType(&pgtype.Type{
		Name: "tstzmultirange", OID: pgtype.TstzmultirangeOID,
		Codec: &pgtype.MultirangeCodec{ElementType: span},
	})
	return nil
}

func openSQLite(ctx context.Context, config Config) (*DB, error) {
	address, err := sqliteaddress.Parse(config.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	inMemory := address.InMemory()
	sharedCache := address.Parameter("cache") == "shared"
	maxOpen := config.MaxOpenConns
	if inMemory && !sharedCache {
		// Every connection to a private memory database has its own.
		maxOpen = 1
	}

	connector, err := sqlite.NewConnector(sqliteDSN(address, maxOpen))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConnect, err)
	}
	sqlDB := sql.OpenDB(sqliteConnector{connector})
	sqlDB.SetMaxOpenConns(maxOpen)
	if inMemory {
		// The data is gone with the last connection, so none is closed before
		// the handle is.
		sqlDB.SetMaxIdleConns(maxOpen)
	} else {
		sqlDB.SetConnMaxIdleTime(config.ConnMaxIdleTime)
		sqlDB.SetConnMaxLifetime(config.ConnMaxLifetime)
	}
	bunDB := bun.NewDB(sqlDB, sqliteDialect{sqlitedialect.New()})
	pingCtx, cancel := context.WithTimeout(ctx, config.PingTimeout)
	defer cancel()
	if err := pingWhileBusy(pingCtx, bunDB); err != nil {
		_ = bunDB.Close()
		return nil, fmt.Errorf("%w: %w", ErrConnect, err)
	}
	return &DB{bun: bunDB, dialect: "sqlite"}, nil
}

// sqliteDSN is what the driver gets: the options of the address as they are
// written, then the framework's own. Of a repeated name the driver reads the
// first value, so the address wins.
func sqliteDSN(address sqliteaddress.Address, maxOpen int) string {
	options := []string{"_foreign_keys=on", "_pragma=journal_mode(WAL)", "_pragma=busy_timeout(5000)"}
	given, _ := url.ParseQuery(address.Options)
	queryOnly := sqliteaddress.Enabled(address.Parameter("_query_only")) ||
		slices.ContainsFunc(given["_pragma"], func(pragma string) bool {
			return strings.HasPrefix(strings.ToLower(strings.TrimSpace(pragma)), "query_only")
		})
	// A transaction takes the write lock when it begins, where the busy timeout
	// applies. One that reads first and writes later cannot wait for it. Two
	// cases cannot take it: a connection that may only read, and a shared cache
	// with several connections, where SQLite refuses at once instead of waiting.
	sharedByConnections := address.Parameter("cache") == "shared" && maxOpen > 1
	if !given.Has("_txlock") && !queryOnly && !sharedByConnections {
		options = append(options, "_txlock=immediate")
	}
	if address.Options != "" {
		options = append([]string{address.Options}, options...)
	}
	return address.URI + "?" + strings.Join(options, "&")
}

// pingWhileBusy opens the first connection, again for as long as SQLite says
// busy: two processes that open a new file together both switch it to WAL, and
// the busy timeout does not cover that.
func pingWhileBusy(ctx context.Context, db *bun.DB) error {
	for delay := time.Millisecond; ; delay = min(2*delay, 50*time.Millisecond) {
		err := db.PingContext(ctx)
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != sqlitelib.SQLITE_BUSY {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
	}
}

func (db *DB) Bun() *bun.DB {
	return db.bun
}

// Pool returns the pgx pool under a PostgreSQL handle, and nil for SQLite.
//
// The pool runs in pgx.QueryExecModeExec unless the address names another
// default_query_exec_mode. In that mode pgx does not ask the server for the
// types of the arguments, so an argument whose PostgreSQL type it cannot tell
// from its Go type, such as a map, a struct or a []byte meant for a json column,
// needs a string or a cast in the SQL. When no transaction pooler is in front, a
// query can instead take pgx.QueryExecModeCacheStatement as its first argument.
func (db *DB) Pool() *pgxpool.Pool {
	return db.pool
}

func (db *DB) Dialect() string { return db.dialect }

func (db *DB) Close() error {
	db.closeOnce.Do(func() {
		db.closeErr = db.bun.Close()
		if db.pool != nil {
			db.pool.Close()
		}
	})
	return db.closeErr
}

func RunInTx(
	ctx context.Context,
	db *DB,
	fn func(context.Context, bun.Tx) error,
) error {
	return db.bun.RunInTx(ctx, nil, fn)
}

func validate(config Config) error {
	switch {
	case config.Driver != "" && config.Driver != "postgres" && config.Driver != "sqlite":
		return fmt.Errorf("%w: Driver must be postgres or sqlite", ErrInvalidConfig)
	case config.DSN == "":
		return fmt.Errorf("%w: DSN is required", ErrInvalidConfig)
	case config.MaxOpenConns <= 0 || config.MaxOpenConns > math.MaxInt32:
		return fmt.Errorf("%w: MaxOpenConns must be between 1 and %d", ErrInvalidConfig, math.MaxInt32)
	case config.ConnMaxIdleTime <= 0:
		return fmt.Errorf("%w: ConnMaxIdleTime must be positive", ErrInvalidConfig)
	case config.ConnMaxLifetime <= 0:
		return fmt.Errorf("%w: ConnMaxLifetime must be positive", ErrInvalidConfig)
	case config.PingTimeout <= 0:
		return fmt.Errorf("%w: PingTimeout must be positive", ErrInvalidConfig)
	default:
		return nil
	}
}
