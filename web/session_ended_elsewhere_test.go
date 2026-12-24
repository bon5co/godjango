package web

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// sessBackend is a session store the tests can empty behind a request's back.
type sessBackend struct {
	name  string
	store scs.Store
	rows  func() int
	wipe  func()
}

func sessBackends(t *testing.T, db *database.DB) []sessBackend {
	t.Helper()
	memory := memstore.New()
	all := func() map[string][]byte {
		stored, err := memory.All()
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	sessDeleteRows(t, db)
	return []sessBackend{
		{
			name:  "SessionStore",
			store: sessPersistent(t, auth.NewBunStore(db)),
			rows:  func() int { return sessRowCount(t, db) },
			wipe:  func() { sessDeleteRows(t, db) },
		},
		{
			name:  "another scs.Store",
			store: memory,
			rows:  func() int { return len(all()) },
			wipe: func() {
				for key := range all() {
					if err := memory.Delete(key); err != nil {
						t.Fatal(err)
					}
				}
			},
		},
	}
}

func TestSessionDeletedWhileARequestRunsStaysDeleted(t *testing.T) {
	put := func(session auth.Session) { session.Put("cart", "lamp") }
	cycle := func(session auth.Session) {
		if err := session.Cycle(); err != nil {
			panic(err)
		}
	}
	flush := func(session auth.Session) {
		if err := session.Flush(); err != nil {
			panic(err)
		}
	}
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, test := range map[string]struct {
			act func(auth.Session)
			// stored says whether the request leaves a session of its own.
			stored bool
			logs   bool
		}{
			"change":                {act: put, logs: true},
			"cycle":                 {act: cycle, logs: true},
			"cycle and change":      {act: func(s auth.Session) { cycle(s); put(s) }, stored: true, logs: true},
			"read only":             {act: func(s auth.Session) { s.Get("cart") }, logs: true},
			"flush":                 {act: flush},
			"cycle and flush":       {act: func(s auth.Session) { cycle(s); flush(s) }},
			"flush and then change": {act: func(s auth.Session) { flush(s); put(s) }, stored: true},
		} {
			for _, backend := range sessBackends(t, db) {
				t.Run(name+"/"+backend.name, func(t *testing.T) {
					backend.wipe()
					logs := sessLogs(t)
					sessions := sessNew(t, sessConfig(), backend.store)
					cookie := sessStored(t, sessions)
					response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
						backend.wipe() // somebody signs out
						test.act(SessionFromRequest(r))
						w.Header().Set("X-Page", "report")
						w.WriteHeader(http.StatusAccepted)
						_, _ = io.WriteString(w, "report")
					}, cookie)
					if response.Code != http.StatusAccepted || response.Body.String() != "report" ||
						response.Result().Header.Get("X-Page") != "report" {
						t.Errorf("response = %d %q, want the handler's own", response.Code, response.Body.String())
					}
					want := 0
					if test.stored {
						want = 1
					}
					cookies := sessCookies(response)
					if backend.rows() != want || len(cookies) != want {
						t.Errorf("sessions stored = %d, cookies = %v, want %d of each", backend.rows(), cookies, want)
					}
					if test.stored && len(cookies) == 1 && (cookies[0].MaxAge < 0 || cookies[0].Value == cookie.Value) {
						t.Errorf("cookie = %v, want a new token", cookies[0])
					}
					if test.logs && !(strings.Contains(logs.String(), "level=DEBUG") && strings.Contains(logs.String(), "ended elsewhere")) {
						t.Errorf("log = %q, want a debug record", logs.String())
					}
					if strings.Contains(logs.String(), "level=ERROR") || strings.Contains(logs.String(), "level=WARN") {
						t.Errorf("log = %q, want nothing above debug", logs.String())
					}
				})
			}
		}
	})
}

// A change saved at a flush, deleted by another request, then changed again.
func TestSessionDeletedAfterAFlushIsNotWrittenAgain(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for _, backend := range sessBackends(t, db) {
			t.Run(backend.name, func(t *testing.T) {
				backend.wipe()
				sessions := sessNew(t, sessConfig(), backend.store)
				cookie := sessStored(t, sessions)
				response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
					session := SessionFromRequest(r)
					session.Put("cart", "lamp")
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Fatal(err)
					}
					if backend.rows() != 1 {
						t.Fatalf("sessions stored at the flush = %d", backend.rows())
					}
					backend.wipe()
					session.Put("cart", "map")
					_, _ = io.WriteString(w, "row")
				}, cookie)
				if backend.rows() != 0 || response.Body.String() != "row" {
					t.Errorf("sessions stored = %d, body %q", backend.rows(), response.Body.String())
				}
				// The other side: a session nobody deleted is written again.
				cookie = sessStored(t, sessions)
				sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
					session := SessionFromRequest(r)
					session.Put("cart", "lamp")
					_ = http.NewResponseController(w).Flush()
					session.Put("cart", "map")
				}, cookie)
				if value, _ := sessValue(sessions, cookie, "cart"); value != "map" {
					t.Errorf("cart = %q, want the change made after the flush", value)
				}
			})
		}
	})
}
