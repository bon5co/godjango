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
	"github.com/uptrace/bun"
)

func TestSessionSignInAndOutInsideRunInTxTouchTheDatabaseAfterwards(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		user := &auth.User{ID: "user-1", PasswordHash: "encoded"}
		for _, step := range []struct {
			name  string
			act   func(auth.Session) error
			calls []string
		}{
			{"sign in", func(s auth.Session) error { return auth.Login(s, user, []byte("secret")) }, []string{"delete", "create"}},
			{"sign out", func(s auth.Session) error { return auth.Logout(s) }, []string{"delete"}},
		} {
			store.taken()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			request.AddCookie(cookie)
			response := httptest.NewRecorder()
			sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				err := database.RunInTx(r.Context(), db, func(ctx context.Context, tx bun.Tx) error {
					if _, err := tx.ExecContext(ctx, "UPDATE auth_users SET email = email"); err != nil {
						return err
					}
					if err := step.act(SessionFromRequest(r)); err != nil {
						return err
					}
					if got := store.taken(); !slices.Equal(got, []string{"find"}) {
						t.Errorf("%s: calls during the handler = %v", step.name, got)
					}
					_, err := io.WriteString(w, "done")
					return err
				})
				if err != nil {
					t.Error(err)
				}
			})).ServeHTTP(response, request)
			cancel()
			if got := store.taken(); !slices.Equal(got, step.calls) {
				t.Errorf("%s: calls = %v, want %v", step.name, got, step.calls)
			}
			if response.Code != http.StatusOK || response.Body.String() != "done" || len(sessCookies(response)) != 1 {
				t.Fatalf("%s: response = %d %q %v", step.name, response.Code, response.Body.String(), sessCookies(response))
			}
			cookie = sessCookies(response)[0]
		}
		if rows := sessRowCount(t, db); rows != 0 {
			t.Errorf("rows after sign-out = %d", rows)
		}
	})
}

func TestSessionThatCannotBeCreatedAfterCycleStaysSignedOut(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		store.fail["create"] = errors.New("database is down")
		response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
			_ = SessionFromRequest(r).Cycle()
			_, _ = io.WriteString(w, "welcome")
		}, cookie)
		if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "welcome") ||
			len(sessCookies(response)) != 0 {
			t.Errorf("response = %d %q %v", response.Code, response.Body.String(), sessCookies(response))
		}
		if rows := sessRowCount(t, db); rows != 0 {
			t.Errorf("rows = %d, want the old one deleted and no new one", rows)
		}
	})
}

func TestSessionRowsGivenUpAreDeletedWhenTheHandlerPanics(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, test := range map[string]struct {
			act  func(auth.Session)
			rows int
		}{
			"cycle":        {func(s auth.Session) { _ = s.Cycle() }, 0},
			"flush":        {func(s auth.Session) { _ = s.Flush(); s.Put("cart", "lamp") }, 0},
			"only a value": {func(s auth.Session) { s.Put("cart", "lamp") }, 1},
		} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				store := sessNewCounting(db)
				sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
				cookie := sessStored(t, sessions)
				before := sessRow(t, store.BunStore, db)
				store.taken()
				boom := errors.New("boom")
				var recovered any
				var response *httptest.ResponseRecorder
				func() {
					defer func() { recovered = recover() }()
					response = sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
						test.act(SessionFromRequest(r))
						_, _ = io.WriteString(w, "half a page")
						panic(boom)
					}, cookie)
				}()
				if recovered != boom || response != nil {
					t.Errorf("recovered = %v, want the handler's panic", recovered)
				}
				if rows := sessRowCount(t, db); rows != test.rows {
					t.Errorf("rows = %d, want %d", rows, test.rows)
				}
				if test.rows == 1 {
					if after := sessRow(t, store.BunStore, db); string(after.Data) != string(before.Data) {
						t.Error("a value was saved although the handler panicked")
					}
					if calls := store.taken(); !slices.Equal(calls, []string{"find"}) {
						t.Errorf("calls = %v", calls)
					}
				}
			})
		}
	})
}

func TestSessionChangedAfterTheResponseStarted(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, test := range map[string]struct {
			stored bool
			act    func(auth.Session)
			rows   int
			value  string
			warns  bool
		}{
			"the client holds the cookie": {stored: true, act: func(s auth.Session) { s.Put("cart", "lamp") }, rows: 1, value: "lamp"},
			"a new session":               {act: func(s auth.Session) { s.Put("cart", "lamp") }, warns: true},
			"a renewed token":             {stored: true, act: func(s auth.Session) { _ = s.Cycle() }, warns: true},
			"flush and a value": {stored: true, act: func(s auth.Session) {
				_ = s.Flush()
				s.Put("cart", "lamp")
			}, warns: true},
			"flush": {stored: true, act: func(s auth.Session) { _ = s.Flush() }},
		} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				logs := sessLogs(t)
				store := auth.NewBunStore(db)
				sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
				var cookie *http.Cookie
				if test.stored {
					cookie = sessStored(t, sessions)
				}
				handler := RequestID()(sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "first ")
					test.act(SessionFromRequest(r))
					_, _ = io.WriteString(w, "second")
				})))
				request := httptest.NewRequest(http.MethodGet, "/", nil)
				request.Header.Set("X-Request-ID", "request-42")
				if cookie != nil {
					request.AddCookie(cookie)
				}
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				if response.Body.String() != "first second" || len(sessCookies(response)) != 0 {
					t.Errorf("response = %q %v", response.Body.String(), sessCookies(response))
				}
				if rows := sessRowCount(t, db); rows != test.rows {
					t.Errorf("rows = %d, want %d", rows, test.rows)
				}
				if test.value != "" {
					if value, _ := sessValue(sessions, cookie, "cart"); value != test.value {
						t.Errorf("cart = %q, want %q", value, test.value)
					}
				}
				warned := strings.Contains(logs.String(), "level=WARN") && strings.Contains(logs.String(), "request_id=request-42")
				if warned != test.warns {
					t.Errorf("warning logged = %v, want %v: %q", warned, test.warns, logs.String())
				}
			})
		}
	})
}
