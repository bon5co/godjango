package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/bon5co/godjango/auth"
)

// sessionWriteTimeout bounds every write of the session middleware, the wait
// for a database connection included.
const sessionWriteTimeout = 5 * time.Second

// sessionWriteContext is the context of one session write. It does not end when
// the client goes away: a sign-out has to happen all the same.
func sessionWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), sessionWriteTimeout)
}

// deferredStore is the store the SCS manager sees. It reads through to the
// application's store, and notes in the request's session what SCS wants
// written or deleted, which the middleware does when it saves.
type deferredStore struct {
	sessions *Sessions
	store    scs.Store
}

func (deferred deferredStore) session(ctx context.Context) *requestSession {
	session, _ := ctx.Value(sessionsContextKey{sessions: deferred.sessions}).(*requestSession)
	return session
}

func (deferred deferredStore) FindCtx(ctx context.Context, key string) ([]byte, bool, error) {
	data, found, err := findSessionData(ctx, deferred.store, key)
	if session := deferred.session(ctx); session != nil && found && err == nil {
		session.row = key
	}
	return data, found, err
}

// DeleteCtx is called by RenewToken and Destroy, under the lock of the session.
// Only the stored session matters: SCS also deletes tokens it never stored.
func (deferred deferredStore) DeleteCtx(ctx context.Context, key string) error {
	if session := deferred.session(ctx); session != nil && key == session.row {
		session.givenUp, session.row = key, ""
	}
	return nil
}

// CommitCtx is called by Commit, under the lock of the session.
func (deferred deferredStore) CommitCtx(ctx context.Context, key string, data []byte, _ time.Time) error {
	if session := deferred.session(ctx); session != nil {
		session.key, session.data = key, data
	}
	return nil
}

func (deferred deferredStore) Find(key string) ([]byte, bool, error) {
	return findSessionData(context.Background(), deferred.store, key)
}

// Delete and Commit complete scs.Store. SCS calls the context methods.
func (deferred deferredStore) Delete(key string) error {
	return deferred.DeleteCtx(context.Background(), key)
}

func (deferred deferredStore) Commit(key string, data []byte, expiry time.Time) error {
	return deferred.CommitCtx(context.Background(), key, data, expiry)
}

// sessionWrites makes the writes of the middleware to the application's store.
// Each call is one write with its own deadline. update, extend and remove
// return auth.ErrSessionNotFound for a session that is not stored, and so does
// find, which only reads.
type sessionWrites interface {
	find(ctx context.Context, key string) error
	create(ctx context.Context, key string, data []byte, expiry time.Time) error
	update(ctx context.Context, key string, data []byte, expiry time.Time) error
	extend(ctx context.Context, key string, expiry time.Time) error
	remove(ctx context.Context, key string) error
}

// persistentWrites writes through a *SessionStore, whose store says itself
// whether the session was there.
type persistentWrites struct{ store *SessionStore }

func (writes persistentWrites) find(ctx context.Context, key string) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	_, err := writes.store.store.StoredSession(ctx, key)
	return err
}

func (writes persistentWrites) create(ctx context.Context, key string, data []byte, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	return writes.store.CreateCtx(ctx, key, data, expiry)
}

func (writes persistentWrites) update(ctx context.Context, key string, data []byte, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	return writes.store.UpdateCtx(ctx, key, data, expiry)
}

func (writes persistentWrites) extend(ctx context.Context, key string, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	return writes.store.ExtendCtx(ctx, key, expiry)
}

func (writes persistentWrites) remove(ctx context.Context, key string) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	return writes.store.store.DeleteSession(ctx, key)
}

// scsWrites writes to any other scs.Store. Such a store cannot say whether the
// session was there, so it is asked before each write to a stored session.
type scsWrites struct{ store scs.Store }

func (writes scsWrites) find(ctx context.Context, key string) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	_, err := writes.stored(ctx, key)
	return err
}

func (writes scsWrites) create(ctx context.Context, key string, data []byte, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	return commitSessionData(ctx, writes.store, key, data, expiry)
}

func (writes scsWrites) update(ctx context.Context, key string, data []byte, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	if _, err := writes.stored(ctx, key); err != nil {
		return err
	}
	return commitSessionData(ctx, writes.store, key, data, expiry)
}

// extend commits the data the store holds now, so that what another request
// changed stays.
func (writes scsWrites) extend(ctx context.Context, key string, expiry time.Time) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	data, err := writes.stored(ctx, key)
	if err != nil {
		return err
	}
	return commitSessionData(ctx, writes.store, key, data, expiry)
}

func (writes scsWrites) remove(ctx context.Context, key string) error {
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	if _, err := writes.stored(ctx, key); err != nil {
		return err
	}
	if store, ok := writes.store.(interface {
		DeleteCtx(context.Context, string) error
	}); ok {
		return store.DeleteCtx(ctx, key)
	}
	return writes.store.Delete(key)
}

func (writes scsWrites) stored(ctx context.Context, key string) ([]byte, error) {
	data, found, err := findSessionData(ctx, writes.store, key)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, auth.ErrSessionNotFound
	}
	return data, nil
}

func findSessionData(ctx context.Context, store scs.Store, key string) ([]byte, bool, error) {
	if withContext, ok := store.(interface {
		FindCtx(context.Context, string) ([]byte, bool, error)
	}); ok {
		return withContext.FindCtx(ctx, key)
	}
	return store.Find(key)
}

func commitSessionData(ctx context.Context, store scs.Store, key string, data []byte, expiry time.Time) error {
	if withContext, ok := store.(interface {
		CommitCtx(context.Context, string, []byte, time.Time) error
	}); ok {
		return withContext.CommitCtx(ctx, key, data, expiry)
	}
	return store.Commit(key, data, expiry)
}

// sessionCookie is the cookie a save asks the response to carry. The empty
// token with the zero expiry is the one that removes the client's cookie.
type sessionCookie struct {
	token  string
	expiry time.Time
}

// save does to the store what the request noted and returns the cookie the
// response has to carry, nil for none. reachable says whether a cookie can
// still reach the client. The response writer and the middleware call it.
func (session *requestSession) save(request *http.Request, reachable bool) (*sessionCookie, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.ended || (!session.changed && session.login == nil) {
		return nil, nil
	}
	ctx := request.Context()
	sessions, manager := session.sessions, session.sessions.manager
	changed, flushed, put, login := session.changed, session.flushed, session.put, session.login
	session.changed, session.flushed, session.put, session.login = false, false, nil, nil

	// Before the first write, so that a failure leaves nothing stored.
	if login != nil {
		if err := session.recordLogin(ctx, login, flushed, put, reachable); err != nil {
			return nil, err
		}
	}
	if !changed {
		return nil, nil
	}

	removed := false
	if key := session.givenUp; key != "" {
		session.givenUp = ""
		switch err := sessions.writes.remove(ctx, key); {
		case err == nil:
			removed = true
		case !errors.Is(err, auth.ErrSessionNotFound):
			return nil, err
		case !flushed:
			// The token was to be renewed, and somebody else ended the session.
			if !session.startOver(put) {
				session.end(request)
				return nil, nil
			}
			slog.DebugContext(ctx, "session was ended elsewhere, only what was put since Cycle is kept",
				"request_id", RequestIDFromContext(ctx))
		}
	}
	if flushed && len(manager.Keys(session.ctx)) == 0 {
		if removed && reachable {
			session.clientToken = ""
			return &sessionCookie{}, nil
		}
		return nil, nil
	}
	token := manager.Token(session.ctx)
	if (token == "" || token != session.clientToken) && !reachable {
		slog.WarnContext(ctx, "session changed after the response started, the new token cannot reach the client",
			"request_id", RequestIDFromContext(ctx))
		return nil, nil
	}
	token, deadline, err := manager.Commit(session.ctx)
	if err != nil {
		return nil, err
	}
	expiry := sessions.expiry(deadline)
	if session.key == session.row {
		err = sessions.writes.update(ctx, session.key, session.data, expiry)
		if errors.Is(err, auth.ErrSessionNotFound) {
			session.end(request)
			return nil, nil
		}
	} else {
		err = sessions.writes.create(ctx, session.key, session.data, expiry)
	}
	if err != nil {
		return nil, err
	}
	session.row, session.saved = session.key, true
	if token == session.clientToken {
		return nil, nil
	}
	session.clientToken = token
	return &sessionCookie{token: token, expiry: deadline}, nil
}

// startOver makes a session that somebody else ended into one of the request's
// own: nothing it held up to the last Cycle stays, only what put names. It
// reports whether the request put anything; the CSRF secret that Cycle stores
// does not count. The caller holds the lock.
func (session *requestSession) startOver(put map[string]bool) bool {
	manager := session.sessions.manager
	keys := manager.Keys(session.ctx)
	if !slices.ContainsFunc(keys, func(key string) bool { return put[key] && key != csrfSessionKey }) {
		return false
	}
	for _, key := range keys {
		if !put[key] {
			manager.Remove(session.ctx, key)
		}
	}
	return true
}

// end records that somebody else deleted the session while this request was
// changing it. The caller holds the lock.
func (session *requestSession) end(request *http.Request) {
	session.ended = true
	slog.DebugContext(request.Context(), "session was ended elsewhere, the change is dropped",
		"request_id", RequestIDFromContext(request.Context()))
}

// extend moves the expiry of a session that the request loaded and did not
// change. A failure does not concern the response.
func (session *requestSession) extend(request *http.Request) {
	session.mu.Lock()
	defer session.mu.Unlock()
	sessions := session.sessions
	if sessions.idle <= 0 || session.ended || session.changed || session.saved || session.row == "" {
		return
	}
	ctx := request.Context()
	err := sessions.writes.extend(ctx, session.row, sessions.expiry(sessions.manager.Deadline(session.ctx)))
	switch {
	case errors.Is(err, auth.ErrSessionNotFound):
		slog.DebugContext(ctx, "session was ended elsewhere, its expiry is not moved",
			"request_id", RequestIDFromContext(ctx))
	case err != nil:
		slog.ErrorContext(ctx, "session expiry could not be moved",
			"request_id", RequestIDFromContext(ctx), "error", err)
	}
}

// discard deletes what Cycle and Flush gave up and saves nothing else. It is
// for a request whose response is not the handler's.
func (session *requestSession) discard(request *http.Request) {
	session.mu.Lock()
	defer session.mu.Unlock()
	key := session.givenUp
	if key == "" {
		return
	}
	session.givenUp = ""
	ctx := request.Context()
	if err := session.sessions.writes.remove(ctx, key); err != nil && !errors.Is(err, auth.ErrSessionNotFound) {
		slog.ErrorContext(ctx, "session could not be deleted",
			"request_id", RequestIDFromContext(ctx), "error", err)
	}
}

// expiry is when a session that is used now expires: after the idle timeout,
// and at its deadline at the latest.
func (sessions *Sessions) expiry(deadline time.Time) time.Time {
	if sessions.idle > 0 {
		if idle := time.Now().Add(sessions.idle).UTC(); idle.Before(deadline) {
			return idle
		}
	}
	return deadline
}
