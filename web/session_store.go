package web

import (
	"context"
	"errors"
	"time"

	"github.com/bon5co/godjango/auth"
)

type PersistentSessionStore interface {
	SaveSession(context.Context, auth.StoredSession) error
	StoredSession(context.Context, string) (auth.StoredSession, error)
	DeleteSession(context.Context, string) error
}

// sessionTransactor is what the auth store offers beyond PersistentSessionStore:
// run a function against a store bound to one transaction, opened READ COMMITTED
// on PostgreSQL whatever default_transaction_isolation says (S3f).
// *auth.BunStore implements it.
type sessionTransactor interface {
	RunInTx(context.Context, func(context.Context, *auth.BunStore) error) error
}

// SessionStore adapts GoDjangGo's auth session persistence to the mature SCS
// session manager.
//
// Its writes (save and delete) run in a transaction when the persistent store
// can open one (*auth.BunStore can), so that on PostgreSQL they run at READ
// COMMITTED whatever the database's default_transaction_isolation is. Two
// requests of one session race on the session row (two tabs, an htmx request
// the page fires): at READ COMMITTED the later write waits and applies, while
// at REPEATABLE READ or SERIALIZABLE it fails with 40001 and SCS answers 500 for
// a request whose page rendered. A single statement cannot choose its
// isolation, so it gets a transaction to do it in. Pass the pool-level store:
// the transaction is opened on the database, not on a transaction the store
// might already be bound to.
type SessionStore struct {
	store PersistentSessionStore
	now   func() time.Time
}

func NewSessionStore(store PersistentSessionStore) (*SessionStore, error) {
	if store == nil {
		return nil, errors.New("godjango web: persistent session store is required")
	}
	return &SessionStore{store: store, now: time.Now}, nil
}

func (store *SessionStore) Delete(token string) error {
	return store.DeleteCtx(context.Background(), token)
}

func (store *SessionStore) Find(token string) ([]byte, bool, error) {
	return store.FindCtx(context.Background(), token)
}

func (store *SessionStore) Commit(token string, data []byte, expiry time.Time) error {
	return store.CommitCtx(context.Background(), token, data, expiry)
}

func (store *SessionStore) DeleteCtx(ctx context.Context, token string) error {
	return store.write(ctx, func(persistent PersistentSessionStore) error {
		return persistent.DeleteSession(ctx, token)
	})
}

// write runs one session write: in a transaction when the persistent store can
// open one (see SessionStore), directly on the store otherwise.
func (store *SessionStore) write(ctx context.Context, fn func(PersistentSessionStore) error) error {
	transactor, ok := store.store.(sessionTransactor)
	if !ok {
		return fn(store.store)
	}
	return transactor.RunInTx(ctx, func(ctx context.Context, tx *auth.BunStore) error {
		return fn(tx)
	})
}

func (store *SessionStore) FindCtx(ctx context.Context, token string) ([]byte, bool, error) {
	session, err := store.store.StoredSession(ctx, token)
	if errors.Is(err, auth.ErrSessionNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !session.ExpiresAt.After(store.now().UTC()) {
		if err := store.DeleteCtx(ctx, token); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	return append([]byte(nil), session.Data...), true, nil
}

func (store *SessionStore) CommitCtx(
	ctx context.Context,
	token string,
	data []byte,
	expiry time.Time,
) error {
	session := auth.StoredSession{
		Key:       token,
		Data:      append([]byte(nil), data...),
		ExpiresAt: expiry.UTC(),
	}
	return store.write(ctx, func(persistent PersistentSessionStore) error {
		return persistent.SaveSession(ctx, session)
	})
}
