package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestSessionResponseIsHeldUntilTheChangedSessionIsStored(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
		for name, end := range map[string]func(w http.ResponseWriter){
			"handler returns": func(http.ResponseWriter) {},
			"flush": func(w http.ResponseWriter) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Fatal(err)
				}
				if stored := sessRowCount(t, db); stored != 1 {
					t.Errorf("rows after the flush = %d, want 1", stored)
				}
			},
			"held body passes 1 MiB": func(w http.ResponseWriter) {
				// Exactly 1 MiB is still held.
				if _, err := w.Write(bytes.Repeat([]byte("x"), maxHeldResponse-len("page"))); err != nil {
					t.Fatal(err)
				}
				if stored := sessRowCount(t, db); stored != 0 {
					t.Errorf("rows with 1 MiB held = %d, want 0", stored)
				}
				if _, err := w.Write([]byte("y")); err != nil {
					t.Fatal(err)
				}
				if stored := sessRowCount(t, db); stored != 1 {
					t.Errorf("rows with more than 1 MiB written = %d, want 1", stored)
				}
			},
		} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
					SessionFromRequest(r).Put("cart", "book")
					w.Header().Set("Trailer", "X-Sum")
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, "page")
					w.Header().Set("X-Late", "not sent")
					w.Header().Set("X-Sum", "42")
					w.Header().Set(http.TrailerPrefix+"X-Extra", "7")
					if stored := sessRowCount(t, db); stored != 0 {
						t.Errorf("rows before the save = %d, want 0", stored)
					}
					end(w)
				}, nil)
				result := response.Result()
				if result.StatusCode != http.StatusCreated || !strings.HasPrefix(response.Body.String(), "page") {
					t.Errorf("response = %d %.20q", result.StatusCode, response.Body.String())
				}
				if result.Header.Get("X-Late") != "" {
					t.Error("a header set after WriteHeader was sent")
				}
				if response.Header().Get("X-Sum") != "42" || response.Header().Get(http.TrailerPrefix+"X-Extra") != "7" {
					t.Errorf("trailers were lost: %v", response.Header())
				}
				if len(sessCookies(response)) != 1 || sessRowCount(t, db) != 1 {
					t.Errorf("cookies %v, rows %d, want one of each", sessCookies(response), sessRowCount(t, db))
				}
			})
		}
	})
}

// What net/http refuses is refused while the response is held.
func TestSessionHeldResponseRefusesWhatNetHTTPRefuses(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
		response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "book")
			w.Header().Set("Content-Length", "3")
			w.WriteHeader(http.StatusOK)
			w.WriteHeader(http.StatusTeapot) // the first status counts
			if _, err := io.WriteString(w, "four"); !errors.Is(err, http.ErrContentLength) {
				t.Errorf("writing past Content-Length = %v", err)
			}
			if _, err := io.WriteString(w, "abc"); err != nil {
				t.Errorf("writing Content-Length bytes = %v", err)
			}
			if sessRowCount(t, db) != 0 {
				t.Error("the response was not held")
			}
		}, nil)
		if response.Code != http.StatusOK || response.Body.String() != "abc" {
			t.Errorf("response = %d %q", response.Code, response.Body.String())
		}

		response = sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "lamp")
			w.WriteHeader(http.StatusNoContent)
			if _, err := io.WriteString(w, "body"); !errors.Is(err, http.ErrBodyNotAllowed) {
				t.Errorf("writing a body with 204 = %v", err)
			}
		}, nil)
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 || len(sessCookies(response)) != 1 {
			t.Errorf("response = %d %q %v", response.Code, response.Body.String(), sessCookies(response))
		}

		defer func() {
			if recover() == nil {
				t.Error("WriteHeader(42) did not panic")
			}
		}()
		sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "map")
			w.WriteHeader(42)
		}, nil)
	})
}

func TestSessionUnchangedRequestsOnlyMoveTheExpiry(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, test := range map[string]struct {
			lifetime, idle time.Duration
			calls          []string
		}{
			"idle timeout":             {24 * time.Hour, 30 * time.Minute, []string{"find", "extend"}},
			"deadline before the idle": {10 * time.Minute, 30 * time.Minute, []string{"find", "extend"}},
			"without an idle timeout":  {24 * time.Hour, 0, []string{"find"}},
		} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				store := sessNewCounting(db)
				config := SessionConfig{CookieName: "s", Lifetime: test.lifetime, IdleTimeout: test.idle}
				sessions := sessNew(t, config, sessPersistent(t, store))
				before := time.Now()
				cookie := sessStored(t, sessions)
				deadline := sessRow(t, store.BunStore, db).ExpiresAt
				if test.idle > 0 && test.idle < test.lifetime {
					deadline = time.Time{}
				}
				store.taken()

				started := time.Now()
				response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
					session := SessionFromRequest(r)
					session.Put("cart", "book") // the value it holds
					session.Delete("absent")
					_, _ = io.WriteString(w, "page")
					if got := store.taken(); !slices.Equal(got, []string{"find"}) {
						t.Errorf("calls before the handler returned = %v", got)
					}
					// Another request changes the session meanwhile.
					row := sessRow(t, store.BunStore, db)
					row.Data = []byte("changed meanwhile")
					row.ExpiresAt = before.Add(time.Minute).UTC()
					if err := store.BunStore.UpdateSession(context.Background(), row); err != nil {
						t.Fatal(err)
					}
				}, cookie)
				finished := time.Now()

				if got := store.taken(); !slices.Equal(got, test.calls[1:]) {
					t.Errorf("calls after the handler returned = %v, want %v", got, test.calls[1:])
				}
				if response.Body.String() != "page" || len(sessCookies(response)) != 0 {
					t.Errorf("response = %q with cookies %v", response.Body.String(), sessCookies(response))
				}
				row := sessRow(t, store.BunStore, db)
				if string(row.Data) != "changed meanwhile" {
					t.Errorf("data = %q, want what the other request wrote", row.Data)
				}
				switch {
				case test.idle == 0:
					if row.ExpiresAt.After(before.Add(2 * time.Minute)) {
						t.Errorf("expiry moved to %v without an idle timeout", row.ExpiresAt)
					}
				case test.idle < test.lifetime:
					if row.ExpiresAt.Before(started.Add(test.idle).Add(-time.Millisecond)) || row.ExpiresAt.After(finished.Add(test.idle)) {
						t.Errorf("expiry = %v, want the request's time plus %v", row.ExpiresAt, test.idle)
					}
				default:
					if !row.ExpiresAt.Equal(deadline) {
						t.Errorf("expiry = %v, want the deadline %v", row.ExpiresAt, deadline)
					}
				}
			})
		}
	})
}

func TestSessionExpiryThatCannotBeMovedIsLoggedAndTheResponseStands(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		logs := sessLogs(t)
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		store.fail["extend"] = errors.New("the disk is full")
		response := sessHandle(sessions, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "page")
		}, cookie)
		if response.Code != http.StatusOK || response.Body.String() != "page" {
			t.Errorf("response = %d %q", response.Code, response.Body.String())
		}
		if !strings.Contains(logs.String(), "the disk is full") || !strings.Contains(logs.String(), "level=ERROR") {
			t.Errorf("log = %q, want the failure", logs.String())
		}
	})
}

func TestSessionThatIsNotStoredAndNotChangedIsLeftAlone(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		look := func(w http.ResponseWriter, r *http.Request) {
			session := SessionFromRequest(r)
			session.Get("cart")
			session.Delete("cart")
			_, _ = io.WriteString(w, "page")
		}
		for name, test := range map[string]struct {
			cookie *http.Cookie
			calls  []string
		}{
			"no cookie":        {nil, nil},
			"an unknown token": {&http.Cookie{Name: "s", Value: "unknown"}, []string{"find"}},
		} {
			response := sessHandle(sessions, look, test.cookie)
			if got := store.taken(); !slices.Equal(got, test.calls) {
				t.Errorf("%s: calls = %v, want %v", name, got, test.calls)
			}
			if len(sessCookies(response)) != 0 || sessRowCount(t, db) != 0 {
				t.Errorf("%s: cookies %v, rows %d", name, sessCookies(response), sessRowCount(t, db))
			}
		}
		// The other side: a change is stored and gets its cookie.
		sessStored(t, sessions)
		if got := store.taken(); !slices.Equal(got, []string{"create"}) {
			t.Errorf("calls of a new session = %v, want one create", got)
		}
	})
}

func TestSessionCountsOnlyRealChanges(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		for name, test := range map[string]struct {
			change func(r *http.Request)
			write  string
		}{
			"the same value": {func(r *http.Request) { SessionFromRequest(r).Put("cart", "book") }, "extend"},
			"an absent key":  {func(r *http.Request) { SessionFromRequest(r).Delete("absent") }, "extend"},
			"an empty value": {func(r *http.Request) { SessionFromRequest(r).Put("note", "") }, "update"},
			"another value":  {func(r *http.Request) { SessionFromRequest(r).Put("cart", "lamp") }, "update"},
			"a present key":  {func(r *http.Request) { SessionFromRequest(r).Delete("cart") }, "update"},
		} {
			store.taken()
			current := sessStored(t, sessions)
			store.taken()
			sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) { test.change(r) }, current)
			if got := store.taken(); !slices.Equal(got, []string{"find", test.write}) {
				t.Errorf("%s: calls = %v, want find, %s", name, got, test.write)
			}
		}
		if _, found := sessValue(sessions, cookie, "cart"); !found {
			t.Error("the session the other cases did not use is gone")
		}
	})
}
