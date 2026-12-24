package web

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bon5co/godjango/auth"
)

// PersistentSessionStore is where SessionStore keeps sessions. *auth.BunStore
// implements it. Creating a session and writing to one that exists are separate
// methods, so that a session somebody deleted stays deleted.
type PersistentSessionStore interface {
	// StoredSession returns the session, or auth.ErrSessionNotFound.
	StoredSession(ctx context.Context, key string) (auth.StoredSession, error)
	// CreateSession stores a session that does not exist yet.
	CreateSession(ctx context.Context, session auth.StoredSession) error
	// UpdateSession replaces the data and the expiry of a session that still
	// exists, and returns auth.ErrSessionNotFound when it does not.
	UpdateSession(ctx context.Context, session auth.StoredSession) error
	// ExtendSession moves the expiry of a session that still exists, and
	// returns auth.ErrSessionNotFound when it does not.
	ExtendSession(ctx context.Context, key string, expiresAt time.Time) error
	// DeleteSession removes the session and returns auth.ErrSessionNotFound
	// when it does not exist.
	DeleteSession(ctx context.Context, key string) error
}

// SessionStore adapts GoDjangGo's auth session persistence to the mature SCS
// session manager.
//
// Every read and write goes through the PersistentSessionStore it was given,
// always: a type that wraps *auth.BunStore to seal, audit or count the session
// data has its own methods called. The isolation of a write is the store's
// business, not this adapter's: *auth.BunStore runs CreateSession,
// UpdateSession, ExtendSession, DeleteSession and DeleteExpiredSessions in a
// transaction opened READ COMMITTED on PostgreSQL whatever the database's
// default_transaction_isolation is. Two requests of one session race on the
// session row (two tabs, an htmx request the page fires): at READ COMMITTED the
// later write waits and applies, while at REPEATABLE READ or SERIALIZABLE it
// fails with 40001 and a request whose page rendered is answered with 500. A
// PersistentSessionStore of an application's own that is not built on
// *auth.BunStore chooses its isolation itself.
type SessionStore struct {
	store PersistentSessionStore
	now   func() time.Time
}

// NewSessionStore adapts store. A store that has a method
// SaveSession(context.Context, auth.StoredSession) error is refused: nothing
// calls that method, so a wrapper that seals or audits the data there would be
// left out without a word. CreateSession, UpdateSession and ExtendSession are
// the writes.
func NewSessionStore(store PersistentSessionStore) (*SessionStore, error) {
	if store == nil {
		return nil, errors.New("godjango web: persistent session store is required")
	}
	if _, ok := store.(interface {
		SaveSession(context.Context, auth.StoredSession) error
	}); ok {
		return nil, fmt.Errorf("godjango web: session store %T has a SaveSession method, which is not called: "+
			"CreateSession, UpdateSession and ExtendSession replaced it", store)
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

// DeleteCtx removes the session. One that is already gone is no error.
func (store *SessionStore) DeleteCtx(ctx context.Context, token string) error {
	err := store.store.DeleteSession(ctx, token)
	if errors.Is(err, auth.ErrSessionNotFound) {
		return nil
	}
	return err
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
		deleteCtx, cancel := sessionWriteContext(ctx)
		defer cancel()
		if err := store.DeleteCtx(deleteCtx, token); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	return append([]byte(nil), session.Data...), true, nil
}

// CommitCtx updates the session when it exists and creates it otherwise. That
// is what SCS asks of a store; it brings a deleted session back, so the session
// middleware uses CreateCtx and UpdateCtx instead.
func (store *SessionStore) CommitCtx(
	ctx context.Context,
	token string,
	data []byte,
	expiry time.Time,
) error {
	err := store.UpdateCtx(ctx, token, data, expiry)
	if !errors.Is(err, auth.ErrSessionNotFound) {
		return err
	}
	created := store.CreateCtx(ctx, token, data, expiry)
	// Another commit of this token may have created it in between.
	if created != nil && store.UpdateCtx(ctx, token, data, expiry) == nil {
		return nil
	}
	return created
}

// CreateCtx stores a session that does not exist yet.
func (store *SessionStore) CreateCtx(
	ctx context.Context,
	token string,
	data []byte,
	expiry time.Time,
) error {
	return store.store.CreateSession(ctx, storedSession(token, data, expiry))
}

// UpdateCtx replaces the data and the expiry of a session that still exists,
// and returns auth.ErrSessionNotFound when it does not.
func (store *SessionStore) UpdateCtx(
	ctx context.Context,
	token string,
	data []byte,
	expiry time.Time,
) error {
	return store.store.UpdateSession(ctx, storedSession(token, data, expiry))
}

// ExtendCtx moves the expiry of a session that still exists, and returns
// auth.ErrSessionNotFound when it does not.
func (store *SessionStore) ExtendCtx(ctx context.Context, token string, expiry time.Time) error {
	return store.store.ExtendSession(ctx, token, expiry.UTC())
}

func storedSession(token string, data []byte, expiry time.Time) auth.StoredSession {
	return auth.StoredSession{
		Key:       token,
		Data:      append([]byte(nil), data...),
		ExpiresAt: expiry.UTC(),
	}
}
