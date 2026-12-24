package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/bon5co/godjango/auth"
)

// pendingLogin is a sign-in the request's session holds whose record is still to
// be written. It is written when the session is saved, so that signing in never
// waits for a database connection while the handler holds one in a transaction.
type pendingLogin struct {
	userID string
	record func(context.Context) error
}

// loginRequest is the Login of RuntimeServices. The time of the login is that of
// the call: user.LastLogin holds it at once and record stores exactly that, so
// that a token made from user afterwards, which is signed over the last login,
// stays valid. With a session of this package's middleware the session changes
// at once and the login is recorded when the session is saved. A session of
// another implementation has no such moment, so there the login is recorded
// first.
func loginRequest(
	request *http.Request,
	session auth.Session,
	user *auth.User,
	secret []byte,
	record func(context.Context, *auth.User, time.Time) error,
) error {
	if session == nil {
		return errNoSession
	}
	// PostgreSQL keeps microseconds, and the value in memory has to be the
	// stored one.
	at := time.Now().UTC().Truncate(time.Microsecond)
	current, deferrable := session.(*requestSession)
	if !deferrable {
		if err := record(request.Context(), user, at); err != nil {
			return err
		}
		user.LastLogin = &at
		return auth.Login(session, user, secret)
	}
	if err := auth.Login(current, user, secret); err != nil {
		return err
	}
	user.LastLogin = &at
	current.recordAtSave(&pendingLogin{userID: user.ID, record: func(ctx context.Context) error {
		return record(ctx, user, at)
	}})
	return nil
}

// recordAtSave has the next save record the login, which holds the response
// until then. A login of who is signed in already changes no value, and then
// nothing but the record is written, so that what another request changed
// meanwhile stays. A later Login or a Flush puts an end to it.
func (session *requestSession) recordAtSave(login *pendingLogin) {
	session.mu.Lock()
	defer session.mu.Unlock()
	session.login = login
}

// recordLogin writes the record of a login, with a deadline of its own, before
// the first write of the save that stores it. When the session is not going to
// be stored with that user signed in, nothing is recorded. The caller holds the
// lock.
func (session *requestSession) recordLogin(
	ctx context.Context,
	login *pendingLogin,
	flushed bool,
	put map[string]bool,
	reachable bool,
) error {
	stores, err := session.storesLogin(ctx, login.userID, flushed, put, reachable)
	if err != nil || !stores {
		return err
	}
	ctx, cancel := sessionWriteContext(ctx)
	defer cancel()
	if err := login.record(ctx); err != nil {
		return fmt.Errorf("godjango web: the login could not be recorded: %w", err)
	}
	return nil
}

// storesLogin reports whether the save that is about to run stores a session
// with this user signed in. It only reads. The caller holds the lock.
func (session *requestSession) storesLogin(
	ctx context.Context,
	userID string,
	flushed bool,
	put map[string]bool,
	reachable bool,
) (bool, error) {
	manager := session.sessions.manager
	if manager.GetString(session.ctx, auth.SessionUserIDKey) != userID {
		return false, nil
	}
	// A new or renewed token cannot reach the client any more.
	if token := manager.Token(session.ctx); !reachable && (token == "" || token != session.clientToken) {
		return false, nil
	}
	// The stored session this save would give up or write. A new session has
	// none, and after Flush it does not matter whether it is still there.
	key := session.givenUp
	if key == "" {
		key = session.row
	}
	if key == "" || flushed {
		return true, nil
	}
	switch err := session.sessions.writes.find(ctx, key); {
	case err == nil:
		return true, nil
	case errors.Is(err, auth.ErrSessionNotFound):
		// Somebody else ended it. After Cycle what was put since starts a
		// session of its own; otherwise the change is dropped.
		return session.givenUp != "" && put[auth.SessionUserIDKey], nil
	default:
		return false, err
	}
}
