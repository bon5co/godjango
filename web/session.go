package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/bon5co/godjango/auth"
)

type SessionConfig struct {
	CookieName  string
	Domain      string
	Path        string
	Lifetime    time.Duration
	IdleTimeout time.Duration
	Secure      bool
	SameSite    http.SameSite
	Persistent  bool
}

// Sessions is the session middleware. SCS supplies the token, its hash, the
// encoding of the values and the cookie; when and how a session is written is
// decided here.
type Sessions struct {
	manager *scs.SessionManager
	writes  sessionWrites
	idle    time.Duration
}

var validCookieName = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)

// NewSessions builds the session middleware on an SCS store.
//
// With a *SessionStore a session that was deleted while a request was running
// (sign-out, another user signing in, a changed password, a sweep) stays
// deleted: the request changes a stored session or nothing. Any other scs.Store
// can only be told to write whether the session is there or not, so the
// middleware looks for it first, and a delete that falls between that look and
// the write is undone. A store without the context methods of SCS gets no
// deadline for its writes.
func NewSessions(config SessionConfig, store scs.Store) (*Sessions, error) {
	if !validCookieName.MatchString(config.CookieName) {
		return nil, errors.New("godjango web: valid session cookie name is required")
	}
	if config.Lifetime <= 0 {
		return nil, errors.New("godjango web: positive session lifetime is required")
	}
	if store == nil {
		return nil, errors.New("godjango web: session store is required")
	}
	path := config.Path
	if path == "" {
		path = "/"
	}
	sameSite := config.SameSite
	if sameSite == 0 {
		sameSite = http.SameSiteLaxMode
	}
	sessions := &Sessions{manager: scs.New(), idle: config.IdleTimeout}
	if persistent, ok := store.(*SessionStore); ok {
		sessions.writes = persistentWrites{store: persistent}
	} else {
		sessions.writes = scsWrites{store: store}
	}
	manager := sessions.manager
	manager.Store = deferredStore{sessions: sessions, store: store}
	manager.Lifetime = config.Lifetime
	// The middleware computes the expiry itself. With an idle timeout SCS would
	// mark every session it loads as modified.
	manager.IdleTimeout = 0
	manager.Cookie.Name = config.CookieName
	manager.Cookie.Domain = config.Domain
	manager.Cookie.HttpOnly = true
	manager.Cookie.Path = path
	manager.Cookie.Secure = config.Secure
	manager.Cookie.SameSite = sameSite
	manager.Cookie.Persist = config.Persistent
	manager.HashTokenInStore = true
	return sessions, nil
}

type requestSessionContextKey struct{}

// sessionsContextKey finds the session a particular Sessions loaded, which is
// not always the one SessionFromRequest answers with.
type sessionsContextKey struct{ sessions *Sessions }

// Middleware loads the session of a request and saves it.
//
// A request that changed its session has it saved before the first byte of the
// response reaches the client. Until then the response is held in memory: up to
// the return of the handler, a flush, or 1 MiB. When the save fails the client
// receives 500 session_unavailable and nothing of the handler's response.
//
// While the session is unchanged nothing is held and nothing is written before
// the handler returns. With an idle timeout the expiry of the session is then
// moved; its data is not rewritten.
func (sessions *Sessions) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		key := sessionsContextKey{sessions: sessions}
		if current, ok := request.Context().Value(key).(*requestSession); ok {
			next.ServeHTTP(response, request.WithContext(withRequestSession(request.Context(), current)))
			return
		}
		entry := response.Header().Clone()
		varyOnCookie(response.Header())
		token := ""
		if cookie, err := request.Cookie(sessions.manager.Cookie.Name); err == nil {
			token = cookie.Value
		}
		current := &requestSession{sessions: sessions}
		ctx, err := sessions.manager.Load(context.WithValue(request.Context(), key, current), token)
		if err != nil {
			serverError(response, request, "session_unavailable", err)
			return
		}
		current.ctx = ctx
		if current.row != "" {
			current.clientToken = token
		}
		writer := &sessionWriter{out: response, request: request, session: current, entry: entry}
		returned := false
		defer func() {
			if !returned {
				// The handler panicked. What it gave up is still given up.
				current.discard(request)
			}
		}()
		next.ServeHTTP(writer, request.WithContext(withRequestSession(ctx, current)))
		returned = true
		writer.finish()
	})
}

// SessionFromRequest returns the session of the request, and nil when it has
// none.
func SessionFromRequest(request *http.Request) auth.Session {
	if request == nil {
		return nil
	}
	current, ok := request.Context().Value(requestSessionContextKey{}).(*requestSession)
	if !ok {
		return nil
	}
	return current
}

func withRequestSession(ctx context.Context, session *requestSession) context.Context {
	return context.WithValue(ctx, requestSessionContextKey{}, session)
}

// requestSession is the session of one request, and the record of what has to
// happen to the stored one. SCS cannot tell whether a session changed: it marks
// every Put, and the mark cannot be reset.
type requestSession struct {
	sessions *Sessions
	ctx      context.Context

	// mu guards everything below.
	mu sync.Mutex
	// clientToken is the token the client holds, "" when it holds none.
	clientToken string
	// row is the store key of the session this request knows to be stored.
	row string
	// givenUp is the key of a stored session that Cycle or Flush gave up and
	// that the next save deletes.
	givenUp string
	// changed and flushed say what happened since the last save.
	changed bool
	flushed bool
	// put holds the keys put since the last Cycle, and is nil when there was no
	// Cycle since the last save.
	put map[string]bool
	// login is a sign-in whose record the next save writes, nil for none.
	login *pendingLogin
	// ended is set when somebody else deleted the session: nothing more of it
	// is written.
	ended bool
	// saved is set once the data was stored during this request.
	saved bool
	// key and data are what SCS last asked its store to write.
	key  string
	data []byte
}

func (session *requestSession) ID() string {
	return session.sessions.manager.Token(session.ctx)
}

func (session *requestSession) Get(key string) (string, bool) {
	manager := session.sessions.manager
	if !manager.Exists(session.ctx, key) {
		return "", false
	}
	return manager.GetString(session.ctx, key), true
}

func (session *requestSession) Put(key, value string) {
	session.mu.Lock()
	defer session.mu.Unlock()
	manager := session.sessions.manager
	// After a Cycle also a value that was there counts as put.
	if session.put != nil {
		session.put[key] = true
	}
	if stored, ok := manager.Get(session.ctx, key).(string); ok && stored == value {
		return
	}
	manager.Put(session.ctx, key, value)
	session.changed = true
}

func (session *requestSession) Delete(key string) {
	session.mu.Lock()
	defer session.mu.Unlock()
	manager := session.sessions.manager
	delete(session.put, key)
	if !manager.Exists(session.ctx, key) {
		return
	}
	manager.Remove(session.ctx, key)
	session.changed = true
}

// Cycle gives the session a new token and keeps its values. The database is not
// touched until the session is saved.
func (session *requestSession) Cycle() error {
	if err := session.renew(); err != nil {
		return err
	}
	return rotateCSRFState(session.ctx)
}

func (session *requestSession) renew() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	if err := session.sessions.manager.RenewToken(session.ctx); err != nil {
		return err
	}
	session.changed = true
	session.put = map[string]bool{}
	return nil
}

// Flush ends the session and empties it. The database is not touched until the
// session is saved.
func (session *requestSession) Flush() error {
	if err := session.destroy(); err != nil {
		return err
	}
	return discardCSRFState(session.ctx)
}

func (session *requestSession) destroy() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	if err := session.sessions.manager.Destroy(session.ctx); err != nil {
		return err
	}
	session.changed, session.flushed, session.login = true, true, nil
	return nil
}

// unsaved reports whether there is a change, or the record of a login, that is
// still to be saved.
func (session *requestSession) unsaved() bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	return (session.changed || session.login != nil) && !session.ended
}
