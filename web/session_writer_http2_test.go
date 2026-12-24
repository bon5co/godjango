package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// sessHTTP2 serves handler behind the session middleware over HTTP/2.
func sessHTTP2(t *testing.T, sessions *Sessions, handler http.HandlerFunc) func(cookie *http.Cookie) *http.Response {
	t.Helper()
	server := httptest.NewUnstartedServer(sessions.Middleware(handler))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	client := server.Client()
	return func(cookie *http.Cookie) *http.Response {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, server.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if response.ProtoMajor != 2 {
			t.Fatalf("protocol = %s", response.Proto)
		}
		return response
	}
}

func TestSessionWriterOverHTTP2(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		t.Run("held response", func(t *testing.T) {
			sessDeleteRows(t, db)
			sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
			get := sessHTTP2(t, sessions, func(w http.ResponseWriter, r *http.Request) {
				SessionFromRequest(r).Put("cart", "book")
				w.Header().Set("Trailer", "X-Sum")
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, "page")
				w.Header().Set("X-Late", "not sent")
				w.Header().Set("X-Sum", "42")
				if sessRowCount(t, db) != 0 {
					t.Error("the session was stored before the response was complete")
				}
			})
			response := get(nil)
			body := sessBody(t, response)
			if response.StatusCode != http.StatusCreated || body != "page" || response.Header.Get("X-Late") != "" ||
				response.Trailer.Get("X-Sum") != "42" {
				t.Errorf("response = %d %q, header %v, trailer %v", response.StatusCode, body, response.Header, response.Trailer)
			}
			if len(response.Cookies()) != 1 || response.Header.Get("Vary") != "Cookie" || sessRowCount(t, db) != 1 {
				t.Errorf("cookies %v, Vary %q, rows %d", response.Cookies(), response.Header.Get("Vary"), sessRowCount(t, db))
			}
		})

		t.Run("flush", func(t *testing.T) {
			sessDeleteRows(t, db)
			sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
			release := make(chan struct{})
			letGoOn := sync.OnceFunc(func() { close(release) })
			get := sessHTTP2(t, sessions, func(w http.ResponseWriter, r *http.Request) {
				controller := http.NewResponseController(w)
				for name, err := range map[string]error{
					"SetReadDeadline":  controller.SetReadDeadline(time.Now().Add(time.Minute)),
					"SetWriteDeadline": controller.SetWriteDeadline(time.Now().Add(time.Minute)),
				} {
					if err != nil {
						t.Errorf("%s = %v", name, err)
					}
				}
				SessionFromRequest(r).Put("stream", "1")
				// HTTP/2 has no connection to take over: nothing is saved for it.
				if _, _, err := controller.Hijack(); !errors.Is(err, http.ErrNotSupported) {
					t.Errorf("Hijack = %v", err)
				}
				if sessRowCount(t, db) != 0 {
					t.Error("stored for a hijack that cannot happen")
				}
				if err := controller.Flush(); err != nil {
					t.Error(err)
				}
				<-release
				_, _ = io.WriteString(w, "data")
			})
			// The header arrives, with the cookie, while the handler waits.
			// Registered after the server, so it runs before the server is closed.
			defer letGoOn()
			response := get(nil)
			if response.StatusCode != http.StatusOK || len(response.Cookies()) != 1 || sessRowCount(t, db) != 1 {
				t.Errorf("response = %d %v, rows %d", response.StatusCode, response.Cookies(), sessRowCount(t, db))
			}
			letGoOn()
			if body := sessBody(t, response); body != "data" {
				t.Errorf("body = %q", body)
			}
		})

		t.Run("failed save", func(t *testing.T) {
			sessDeleteRows(t, db)
			store := sessNewCounting(db)
			store.fail["create"] = errors.New("database is down")
			sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
			written := make(chan error, 1)
			get := sessHTTP2(t, sessions, func(w http.ResponseWriter, r *http.Request) {
				SessionFromRequest(r).Put("cart", "book")
				w.Header().Set("X-Page", "report")
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, "order placed")
				_ = http.NewResponseController(w).Flush()
				_, err := io.WriteString(w, "more")
				written <- err
			})
			response := get(nil)
			body := sessBody(t, response)
			if response.StatusCode != http.StatusInternalServerError ||
				body != "{\"code\":\"session_unavailable\",\"request_id\":\"\"}\n" {
				t.Errorf("response = %d %q", response.StatusCode, body)
			}
			if len(response.Cookies()) != 0 || response.Header.Get("X-Page") != "" || sessRowCount(t, db) != 0 {
				t.Errorf("cookies %v, header %v, rows %d", response.Cookies(), response.Header, sessRowCount(t, db))
			}
			if err := <-written; err == nil {
				t.Error("Write after a failed save succeeded")
			}
		})
	})
}
