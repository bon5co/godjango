package auth

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

var ErrSessionNotFound = errors.New("godjango auth: session not found")

type StoredSession struct {
	Key       string
	Data      []byte
	ExpiresAt time.Time
}

type sessionModel struct {
	bun.BaseModel `bun:"table:auth_sessions,alias:s"`
	SessionKey    string    `bun:"session_key,pk"`
	Data          []byte    `bun:"data,notnull"`
	ExpiresAt     time.Time `bun:"expires_at,notnull"`
}

// sessionSweepLock is the first key of the PostgreSQL advisory lock that sweeps
// of the session table take turns on; the second key is the table.
const sessionSweepLock int32 = 0x67646a73

// writeSession runs one session write (create, update, extend, delete, sweep).
// On PostgreSQL it runs in a transaction opened READ COMMITTED whatever the
// database's default_transaction_isolation is. Two requests of one session race
// on the session row (two tabs, an htmx request the page fires), and a request
// that finds an expired session deletes the row a sweep is deleting too: at
// READ COMMITTED the later statement waits for the earlier one and applies,
// while at REPEATABLE READ or SERIALIZABLE it fails with 40001 ("could not
// serialize access due to concurrent delete"), and a request whose page had
// rendered is answered with 500. A single statement cannot choose its
// isolation, so it gets a transaction to do it in. The write lives here, in the
// store's own methods, so every caller gets it, including a type that wraps
// *BunStore and overrides or calls them. Inside a transaction already open (a
// store from RunInTx) the write is a savepoint and takes that transaction's
// isolation. SQLite runs the statement as it is: one statement is atomic there
// and takes no options.
func (store *BunStore) writeSession(ctx context.Context, write func(context.Context, bun.IDB) error) error {
	if store.dialect == "sqlite" {
		return write(ctx, store.idb)
	}
	options := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	return store.runInTx(ctx, options, func(ctx context.Context, tx bun.Tx) error {
		return write(ctx, tx)
	})
}

// CreateSession stores a session that does not exist yet. It fails when the key
// is taken.
func (store *BunStore) CreateSession(ctx context.Context, session StoredSession) error {
	model, err := newSessionModel(session)
	if err != nil {
		return err
	}
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		_, err := idb.NewInsert().Model(model).Exec(ctx)
		return err
	})
}

// UpdateSession replaces the data and the expiry of a session that still
// exists, and returns ErrSessionNotFound when it does not. It never brings a
// deleted session back.
func (store *BunStore) UpdateSession(ctx context.Context, session StoredSession) error {
	model, err := newSessionModel(session)
	if err != nil {
		return err
	}
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		return oneSession(idb.NewUpdate().
			Model(model).
			Column("data", "expires_at").
			WherePK().
			Exec(ctx))
	})
}

// ExtendSession moves the expiry of a session that still exists and leaves its
// data as it is. It returns ErrSessionNotFound when the session does not exist.
func (store *BunStore) ExtendSession(ctx context.Context, key string, expiresAt time.Time) error {
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		return oneSession(idb.NewUpdate().
			Model((*sessionModel)(nil)).
			Set("expires_at = ?", expiresAt).
			Where("session_key = ?", key).
			Exec(ctx))
	})
}

func newSessionModel(session StoredSession) (*sessionModel, error) {
	if session.Key == "" {
		return nil, errors.New("godjango auth: session key is required")
	}
	return &sessionModel{
		SessionKey: session.Key,
		Data:       append([]byte(nil), session.Data...),
		ExpiresAt:  session.ExpiresAt,
	}, nil
}

// oneSession turns a statement that was about one session, and matched none,
// into ErrSessionNotFound.
func oneSession(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrSessionNotFound
	}
	return nil
}

func (store *BunStore) StoredSession(ctx context.Context, key string) (StoredSession, error) {
	model := new(sessionModel)
	err := store.idb.NewSelect().
		Model(model).
		Where("session_key = ?", key).
		Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return StoredSession{}, ErrSessionNotFound
	}
	if err != nil {
		return StoredSession{}, err
	}
	return StoredSession{
		Key:       model.SessionKey,
		Data:      append([]byte(nil), model.Data...),
		ExpiresAt: model.ExpiresAt,
	}, nil
}

// DeleteSession removes the session and returns ErrSessionNotFound when it does
// not exist.
func (store *BunStore) DeleteSession(ctx context.Context, key string) error {
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		return oneSession(idb.NewDelete().
			Model((*sessionModel)(nil)).
			Where("session_key = ?", key).
			Exec(ctx))
	})
}

// DeleteExpiredSessions removes every session that has expired at now and
// returns how many it removed. On PostgreSQL concurrent sweeps take turns: two
// that delete the same rows in different orders deadlock. The rows one sweep is
// deleting are gone when the next one looks.
func (store *BunStore) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	var deleted int64
	err := store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		if store.dialect != "sqlite" {
			if _, err := idb.NewRaw(
				"SELECT pg_advisory_xact_lock(?, 'auth_sessions'::regclass::oid::integer)",
				sessionSweepLock,
			).Exec(ctx); err != nil {
				return err
			}
		}
		result, err := idb.NewDelete().
			Model((*sessionModel)(nil)).
			Where("expires_at <= ?", now).
			Exec(ctx)
		if err != nil {
			return err
		}
		deleted, err = result.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
