package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

var (
	turnAlice  = &auth.User{ID: "0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41", Username: "alice", PasswordHash: "!alice"}
	turnBob    = &auth.User{ID: "0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d42", Username: "bob", PasswordHash: "!bob"}
	turnSecret = []byte("secret")
)

// turnLogins stands in for the manager: it notes each login it is asked to
// record, in the order of the writes of the store.
type turnLogins struct {
	store *sessCounting
	fail  error
	// seen is the context of the last record.
	seen func(context.Context)
}

func (logins *turnLogins) record(ctx context.Context, user *auth.User, _ time.Time) error {
	logins.store.mu.Lock()
	logins.store.calls = append(logins.store.calls, "record "+user.Username)
	logins.store.mu.Unlock()
	if logins.seen != nil {
		logins.seen(ctx)
	}
	return logins.fail
}

type turnSite struct {
	t        *testing.T
	db       *database.DB
	store    *sessCounting
	sessions *Sessions
	logins   *turnLogins
}

func turnEachDatabase(t *testing.T, run func(t *testing.T, site turnSite)) {
	t.Helper()
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		run(t, turnSite{
			t: t, db: db, store: store,
			sessions: sessNew(t, sessConfig(), sessPersistent(t, store)),
			logins:   &turnLogins{store: store},
		})
	})
}

func (site turnSite) login(request *http.Request, user *auth.User) {
	site.t.Helper()
	if err := loginRequest(request, SessionFromRequest(request), user, turnSecret, site.logins.record); err != nil {
		site.t.Errorf("Login of %s: %v", user.Username, err)
	}
}

// serve runs handler behind the session middleware and returns the response and
// what the store was asked to do, the loads left out.
func (site turnSite) serve(cookie *http.Cookie, handler func(http.ResponseWriter, *http.Request)) (*httptest.ResponseRecorder, []string) {
	site.store.taken()
	response := sessHandle(site.sessions, handler, cookie)
	calls := slices.DeleteFunc(site.store.taken(), func(call string) bool { return call == "find" })
	return response, calls
}

// signedIn stores a session signed in as user and returns its cookie.
func (site turnSite) signedIn(user *auth.User) *http.Cookie {
	site.t.Helper()
	response, _ := site.serve(nil, func(_ http.ResponseWriter, r *http.Request) { site.login(r, user) })
	cookies := sessCookies(response)
	if len(cookies) != 1 {
		site.t.Fatalf("signing %s in set %v", user.Username, cookies)
	}
	return cookies[0]
}

func turnSignedInAs(sessions *Sessions, cookie *http.Cookie) string {
	id, _ := sessValue(sessions, cookie, auth.SessionUserIDKey)
	return id
}

func TestLoginIsRecordedOnceBeforeTheFirstWriteOfTheSession(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		response, calls := site.serve(nil, func(w http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			if id, _ := SessionFromRequest(r).Get(auth.SessionUserIDKey); id != turnAlice.ID {
				t.Errorf("after Login the session holds %q, want alice at once", id)
			}
			if calls := site.store.taken(); slices.Contains(calls, "record alice") {
				t.Errorf("Login recorded at once: %v", calls)
			}
			// A flush saves; the return of the handler has nothing left.
			w.(http.Flusher).Flush()
		})
		if response.Code != http.StatusOK || len(sessCookies(response)) != 1 {
			t.Fatalf("signing in = %d with %v", response.Code, sessCookies(response))
		}
		if !slices.Equal(calls, []string{"record alice", "create"}) {
			t.Errorf("a new session: %v, want the record and then the row", calls)
		}
		if got := turnSignedInAs(site.sessions, sessCookies(response)[0]); got != turnAlice.ID {
			t.Errorf("the stored session holds %q", got)
		}
		sessDeleteRows(t, site.db)

		// A visitor whose session is replaced: the record comes before the old
		// row is deleted.
		_, calls = site.serve(sessStored(t, site.sessions), func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
		})
		if !slices.Equal(calls, []string{"record alice", "delete", "create"}) {
			t.Errorf("a stored visitor: %v", calls)
		}
		sessDeleteRows(t, site.db)

		// Signing in again as who is signed in changes no value and is a login
		// all the same. The record comes before the response; the data is not
		// rewritten, so what another request changed meanwhile stays.
		cookie := site.signedIn(turnAlice)
		response, calls = site.serve(cookie, func(w http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			sessHandle(site.sessions, func(_ http.ResponseWriter, r *http.Request) {
				SessionFromRequest(r).Put("cart", "book")
			}, cookie)
			site.store.taken()
			_, _ = io.WriteString(w, "welcome back")
		})
		if response.Code != http.StatusOK || response.Body.String() != "welcome back" || len(sessCookies(response)) != 0 {
			t.Errorf("signing in again = %d %q %v", response.Code, response.Body, sessCookies(response))
		}
		if !slices.Equal(calls, []string{"record alice", "extend"}) || sessRowCount(t, site.db) != 1 {
			t.Errorf("signing in again wrote %v, %d rows", calls, sessRowCount(t, site.db))
		}
		if value, _ := sessValue(site.sessions, cookie, "cart"); value != "book" {
			t.Errorf("what another request put is %q, want it kept", value)
		}
	})
}

func TestTheRecordOfALoginHasItsOwnDeadline(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var cancelled error
		var within time.Duration
		site.logins.seen = func(ctx context.Context) {
			cancelled = ctx.Err()
			if deadline, ok := ctx.Deadline(); ok {
				within = time.Until(deadline)
			}
		}
		handler := site.sessions.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			// The client goes away.
			cancel()
		}))
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx))
		if cancelled != nil {
			t.Errorf("the record ran under a context that ended: %v", cancelled)
		}
		if within <= 0 || within > 5*time.Second {
			t.Errorf("the record had %v left, want at most 5s", within)
		}
		if sessRowCount(t, site.db) != 1 {
			t.Errorf("%d rows, want the session stored", sessRowCount(t, site.db))
		}
	})
}

func TestALoginThatCannotBeRecordedFailsTheSave(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		down := errors.New("the users table is down")
		for name, prepare := range map[string]func() *http.Cookie{
			"a new visitor":            func() *http.Cookie { return nil },
			"a visitor with a session": func() *http.Cookie { return sessStored(t, site.sessions) },
			"somebody else signed in":  func() *http.Cookie { return site.signedIn(turnBob) },
		} {
			sessDeleteRows(t, site.db)
			site.logins.fail = nil
			cookie := prepare()
			site.logins.fail = down
			logged := sessLogs(t)
			response, calls := site.serve(cookie, func(w http.ResponseWriter, r *http.Request) {
				site.login(r, turnAlice)
				_, _ = io.WriteString(w, "welcome")
			})
			if response.Code != http.StatusInternalServerError ||
				!strings.Contains(response.Body.String(), "session_unavailable") ||
				strings.Contains(response.Body.String(), "welcome") {
				t.Errorf("%s: %d %q, want 500 session_unavailable alone", name, response.Code, response.Body)
			}
			if cookies := sessCookies(response); len(cookies) != 0 {
				t.Errorf("%s: cookies %v", name, cookies)
			}
			if slices.Contains(calls, "create") || slices.Contains(calls, "update") {
				t.Errorf("%s: the session was written: %v", name, calls)
			}
			if rows := sessRowCount(t, site.db); rows != 0 {
				t.Errorf("%s: %d session rows, want none", name, rows)
			}
			if got := strings.Count(logged.String(), "the users table is down"); got != 1 {
				t.Errorf("%s: the cause was logged %d times:\n%s", name, got, logged)
			}
		}

		// Who is signed in already stays as stored.
		sessDeleteRows(t, site.db)
		site.logins.fail = nil
		cookie := site.signedIn(turnAlice)
		site.logins.fail = down
		response, calls := site.serve(cookie, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
		})
		if response.Code != http.StatusInternalServerError || !slices.Equal(calls, []string{"record alice"}) {
			t.Errorf("signing in again = %d %v", response.Code, calls)
		}
	})
}

func TestALoginThatIsNotStoredIsNotRecorded(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		recorded := func(calls []string) []string {
			return slices.DeleteFunc(slices.Clone(calls), func(call string) bool { return !strings.HasPrefix(call, "record ") })
		}
		check := func(name string, calls, want []string) {
			t.Helper()
			if got := recorded(calls); !slices.Equal(got, want) {
				t.Errorf("%s: recorded %v, want %v (%v)", name, got, want, calls)
			}
			sessDeleteRows(t, site.db)
		}

		_, calls := site.serve(nil, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			if err := SessionFromRequest(r).Flush(); err != nil {
				t.Error(err)
			}
		})
		check("Flush after Login", calls, []string{})

		_, calls = site.serve(nil, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			site.login(r, turnBob)
		})
		check("a second Login", calls, []string{"record bob"})

		_, calls = site.serve(nil, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			if err := auth.Login(SessionFromRequest(r), turnBob, turnSecret); err != nil {
				t.Error(err)
			}
		})
		check("auth.Login of another user afterwards", calls, []string{})

		site.store.taken()
		func() {
			defer func() { _ = recover() }()
			sessHandle(site.sessions, func(_ http.ResponseWriter, r *http.Request) {
				site.login(r, turnAlice)
				panic("the handler gave up")
			}, nil)
		}()
		check("a panic", site.store.taken(), []string{})

		logged := sessLogs(t)
		response, calls := site.serve(nil, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "started")
			site.login(r, turnAlice)
		})
		if response.Code != http.StatusOK || sessRowCount(t, site.db) != 0 || !strings.Contains(logged.String(), "cannot reach the client") {
			t.Errorf("a late Login = %d with %d rows, logged %s", response.Code, sessRowCount(t, site.db), logged)
		}
		check("a Login after the response started", calls, []string{})

		// Somebody else ends the session while the request signs in.
		cookie := site.signedIn(turnAlice)
		response, calls = site.serve(cookie, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			sessDeleteRows(t, site.db)
		})
		if response.Code != http.StatusOK || len(sessCookies(response)) != 0 || sessRowCount(t, site.db) != 0 {
			t.Errorf("signing in to an ended session = %d %v, %d rows", response.Code, sessCookies(response), sessRowCount(t, site.db))
		}
		check("an ended session", calls, []string{})

		cookie = sessStored(t, site.sessions)
		_, calls = site.serve(cookie, func(_ http.ResponseWriter, r *http.Request) {
			site.login(r, turnAlice)
			if err := SessionFromRequest(r).Cycle(); err != nil {
				t.Error(err)
			}
			sessDeleteRows(t, site.db)
		})
		if rows := sessRowCount(t, site.db); rows != 0 {
			t.Errorf("a Login before the last Cycle left %d rows of an ended session", rows)
		}
		check("Cycle after Login on an ended session", calls, []string{})

		// What is put after Cycle, or after Flush, is a session of its own even
		// when the old one was ended elsewhere.
		cookie = sessStored(t, site.sessions)
		response, calls = site.serve(cookie, func(_ http.ResponseWriter, r *http.Request) {
			sessDeleteRows(t, site.db)
			site.login(r, turnAlice)
		})
		if sessRowCount(t, site.db) != 1 || len(sessCookies(response)) != 1 {
			t.Errorf("a new login on an ended visitor session: %d rows, %v", sessRowCount(t, site.db), sessCookies(response))
		}
		check("a new login on an ended visitor session", calls, []string{"record alice"})

		cookie = site.signedIn(turnBob)
		_, calls = site.serve(cookie, func(_ http.ResponseWriter, r *http.Request) {
			sessDeleteRows(t, site.db)
			site.login(r, turnAlice)
		})
		if sessRowCount(t, site.db) != 1 {
			t.Errorf("another user on an ended session: %d rows", sessRowCount(t, site.db))
		}
		check("another user on an ended session", calls, []string{"record alice"})
	})
}

func TestALoginTheClientCanStillKeepIsRecordedLate(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		cookie := site.signedIn(turnAlice)
		_, calls := site.serve(cookie, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "started")
			site.login(r, turnAlice)
		})
		if !slices.Equal(calls, []string{"record alice", "extend"}) {
			t.Errorf("signing in again after the response started: %v", calls)
		}
	})
}

func TestAHijackRecordsOnlyALoginThatIsStored(t *testing.T) {
	turnEachDatabase(t, func(t *testing.T, site turnSite) {
		cookie := site.signedIn(turnAlice)
		for name, test := range map[string]struct {
			cookie *http.Cookie
			want   []string
		}{
			"a token the client holds": {cookie, []string{"record alice"}},
			"a new token":              {nil, []string{}},
		} {
			site.store.taken()
			taken := make(chan []string, 1)
			// The client has its answer before the middleware is done with the
			// session, and what it does last belongs to this request.
			returned := make(chan struct{})
			middleware := site.sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				site.login(r, turnAlice)
				connection, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					taken <- nil
					return
				}
				taken <- site.store.taken()
				_, _ = io.WriteString(connection, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
				_ = connection.Close()
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(returned)
				middleware.ServeHTTP(w, r)
			}))
			request, err := http.NewRequest(http.MethodGet, server.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			if test.cookie != nil {
				request.AddCookie(test.cookie)
			}
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			<-returned
			calls := slices.DeleteFunc(<-taken, func(call string) bool { return call == "find" })
			if !slices.Equal(calls, test.want) {
				t.Errorf("%s: %v, want %v", name, calls, test.want)
			}
			server.Close()
		}
	})
}

// turnForeignSession is a session this package did not make.
type turnForeignSession struct {
	values map[string]string
	did    *[]string
}

func (session turnForeignSession) ID() string { return "foreign" }

func (session turnForeignSession) Get(key string) (string, bool) {
	value, ok := session.values[key]
	return value, ok
}

func (session turnForeignSession) Put(key, value string) {
	*session.did = append(*session.did, "put")
	session.values[key] = value
}

func (session turnForeignSession) Delete(key string) { delete(session.values, key) }

func (session turnForeignSession) Cycle() error {
	*session.did = append(*session.did, "cycle")
	return nil
}

func (session turnForeignSession) Flush() error {
	clear(session.values)
	return nil
}

func TestLoginRecordsFirstForASessionOfAnotherImplementation(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	var did []string
	session := turnForeignSession{values: map[string]string{}, did: &did}
	down := errors.New("down")
	var fail error
	record := func(context.Context, *auth.User, time.Time) error {
		did = append(did, "record")
		return fail
	}

	fail = down
	if err := loginRequest(request, session, turnAlice, turnSecret, record); !errors.Is(err, down) {
		t.Errorf("Login = %v, want the error of the record", err)
	}
	if !slices.Equal(did, []string{"record"}) || len(session.values) != 0 {
		t.Errorf("a failed record left %v and did %v", session.values, did)
	}

	fail, did = nil, nil
	if err := loginRequest(request, session, turnAlice, turnSecret, record); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(did, []string{"record", "cycle", "put", "put"}) {
		t.Errorf("did %v, want the record before the session changes", did)
	}

	did = nil
	if err := loginRequest(request, nil, turnAlice, turnSecret, record); !errors.Is(err, errNoSession) || len(did) != 0 {
		t.Errorf("Login without a session = %v after %v", err, did)
	}
}
