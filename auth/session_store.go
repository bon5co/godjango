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

// writeSession runs one session write (save, delete, sweep). On PostgreSQL it
// runs in a transaction opened READ COMMITTED whatever the database's
// default_transaction_isolation is. Two requests of one session race on the
// session row (two tabs, an htmx request the page fires), and a request that
// finds an expired session deletes the row a sweep is deleting too: at READ
// COMMITTED the later statement waits for the earlier one and applies, while at
// REPEATABLE READ or SERIALIZABLE it fails with 40001 ("could not serialize
// access due to concurrent delete"), and scs answers 500 for a request whose
// page had rendered. A single statement cannot choose its isolation, so it gets
// a transaction to do it in. The write lives here, in the store's own methods,
// so every caller gets it, including a type that wraps *BunStore and overrides
// or calls them. Inside a transaction already open (a store from RunInTx) the
// write is a savepoint and takes that transaction's isolation. SQLite runs the
// statement as it is: one statement is atomic there and takes no options.
func (store *BunStore) writeSession(ctx context.Context, write func(context.Context, bun.IDB) error) error {
	if store.dialect == "sqlite" {
		return write(ctx, store.idb)
	}
	options := &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	// The write runs under this call's context, not the one Bun passes: inside an
	// open transaction that would be the outer transaction's.
	return store.idb.RunInTx(ctx, options, func(_ context.Context, tx bun.Tx) error {
		return write(ctx, tx)
	})
}

func (store *BunStore) SaveSession(ctx context.Context, session StoredSession) error {
	if session.Key == "" {
		return errors.New("godjango auth: session key is required")
	}
	model := &sessionModel{
		SessionKey: session.Key,
		Data:       append([]byte(nil), session.Data...),
		ExpiresAt:  session.ExpiresAt,
	}
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		_, err := idb.NewInsert().
			Model(model).
			On("CONFLICT (session_key) DO UPDATE").
			Set("data = EXCLUDED.data").
			Set("expires_at = EXCLUDED.expires_at").
			Exec(ctx)
		return err
	})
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

func (store *BunStore) DeleteSession(ctx context.Context, key string) error {
	return store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
		_, err := idb.NewDelete().
			Model((*sessionModel)(nil)).
			Where("session_key = ?", key).
			Exec(ctx)
		return err
	})
}

func (store *BunStore) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	var deleted int64
	err := store.writeSession(ctx, func(ctx context.Context, idb bun.IDB) error {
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
