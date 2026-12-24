package web

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/project"
)

// sessDialects are the databases the session tests run on. The integration
// build adds PostgreSQL.
var sessDialects = map[string]func(testing.TB, ...project.App) *database.DB{"sqlite": testdb.SQLite}

func sessEachDatabase(t *testing.T, run func(t *testing.T, db *database.DB)) {
	t.Helper()
	for name, open := range sessDialects {
		t.Run(name, func(t *testing.T) { run(t, open(t, auth.App)) })
	}
}

// sessConfig is the session settings of a generated project, without Secure.
func sessConfig() SessionConfig {
	return SessionConfig{CookieName: "s", Lifetime: 24 * time.Hour, IdleTimeout: 30 * time.Minute}
}

func sessNew(t testing.TB, config SessionConfig, store scs.Store) *Sessions {
	t.Helper()
	sessions, err := NewSessions(config, store)
	if err != nil {
		t.Fatal(err)
	}
	return sessions
}

func sessPersistent(t testing.TB, store PersistentSessionStore) *SessionStore {
	t.Helper()
	adapter, err := NewSessionStore(store)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

// sessHandle serves one request through the session middleware and handler.
func sessHandle(sessions *Sessions, handler func(w http.ResponseWriter, r *http.Request), cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	sessions.Middleware(http.HandlerFunc(handler)).ServeHTTP(response, request)
	return response
}

// sessCookies are the session cookies a response carries.
func sessCookies(response *httptest.ResponseRecorder) []*http.Cookie {
	var cookies []*http.Cookie
	for _, cookie := range response.Result().Cookies() {
		if cookie.Name == "s" {
			cookies = append(cookies, cookie)
		}
	}
	return cookies
}

// sessStored stores a new session holding cart=book and returns its cookie.
func sessStored(t testing.TB, sessions *Sessions) *http.Cookie {
	t.Helper()
	response := sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) {
		SessionFromRequest(r).Put("cart", "book")
	}, nil)
	cookies := sessCookies(response)
	if response.Code != http.StatusOK || len(cookies) != 1 || cookies[0].Value == "" {
		t.Fatalf("storing a session = %d with cookies %v", response.Code, cookies)
	}
	return cookies[0]
}

// sessValue reads a value of the session the cookie names.
func sessValue(sessions *Sessions, cookie *http.Cookie, key string) (value string, found bool) {
	sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) {
		value, found = SessionFromRequest(r).Get(key)
	}, cookie)
	return value, found
}

func sessRowCount(t testing.TB, db *database.DB) int {
	t.Helper()
	var count int
	if err := db.Bun().NewRaw("SELECT count(*) FROM auth_sessions").Scan(context.Background(), &count); err != nil {
		t.Fatal(err)
	}
	return count
}

// sessRow is the only stored session.
func sessRow(t testing.TB, store *auth.BunStore, db *database.DB) auth.StoredSession {
	t.Helper()
	var key string
	if err := db.Bun().NewRaw("SELECT session_key FROM auth_sessions").Scan(context.Background(), &key); err != nil {
		t.Fatal(err)
	}
	stored, err := store.StoredSession(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return stored
}

func sessDeleteRows(t testing.TB, db *database.DB) {
	t.Helper()
	if _, err := db.Bun().ExecContext(context.Background(), "DELETE FROM auth_sessions"); err != nil {
		t.Fatal(err)
	}
}

// sessCounting is a persistent store that records what it is asked, and fails
// the operations named in fail.
type sessCounting struct {
	*auth.BunStore
	mu    sync.Mutex
	calls []string
	fail  map[string]error
	// observe, when set, sees the context of every write.
	observe func(operation string, ctx context.Context)
}

func sessNewCounting(db *database.DB) *sessCounting {
	return &sessCounting{BunStore: auth.NewBunStore(db), fail: map[string]error{}}
}

func (store *sessCounting) record(operation string, ctx context.Context) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.calls = append(store.calls, operation)
	if store.observe != nil && operation != "find" {
		store.observe(operation, ctx)
	}
	return store.fail[operation]
}

// taken returns the calls since the last time and forgets them.
func (store *sessCounting) taken() []string {
	store.mu.Lock()
	defer store.mu.Unlock()
	calls := slices.Clone(store.calls)
	store.calls = nil
	return calls
}

func (store *sessCounting) StoredSession(ctx context.Context, key string) (auth.StoredSession, error) {
	if err := store.record("find", ctx); err != nil {
		return auth.StoredSession{}, err
	}
	return store.BunStore.StoredSession(ctx, key)
}

func (store *sessCounting) CreateSession(ctx context.Context, session auth.StoredSession) error {
	if err := store.record("create", ctx); err != nil {
		return err
	}
	return store.BunStore.CreateSession(ctx, session)
}

func (store *sessCounting) UpdateSession(ctx context.Context, session auth.StoredSession) error {
	if err := store.record("update", ctx); err != nil {
		return err
	}
	return store.BunStore.UpdateSession(ctx, session)
}

func (store *sessCounting) ExtendSession(ctx context.Context, key string, expiresAt time.Time) error {
	if err := store.record("extend", ctx); err != nil {
		return err
	}
	return store.BunStore.ExtendSession(ctx, key, expiresAt)
}

func (store *sessCounting) DeleteSession(ctx context.Context, key string) error {
	if err := store.record("delete", ctx); err != nil {
		return err
	}
	return store.BunStore.DeleteSession(ctx, key)
}

type sessLogBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (log *sessLogBuffer) Write(data []byte) (int, error) {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.buffer.Write(data)
}

func (log *sessLogBuffer) String() string {
	log.mu.Lock()
	defer log.mu.Unlock()
	return log.buffer.String()
}

// sessLogs collects what is logged during the test, debug records included.
func sessLogs(t testing.TB) *sessLogBuffer {
	t.Helper()
	logs := &sessLogBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func sessBody(t testing.TB, response *http.Response) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
