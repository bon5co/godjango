package web

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// sessServer serves handler behind the session middleware over HTTP/1.1 and
// waits, when closed, for every handler to return.
func sessServer(t *testing.T, sessions *Sessions, handler func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, func(path string, cookie *http.Cookie) *http.Response, <-chan struct{}) {
	t.Helper()
	returned := make(chan struct{}, 16)
	wrapped := sessions.Middleware(http.HandlerFunc(handler))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { returned <- struct{}{} }()
		wrapped.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server, func(path string, cookie *http.Cookie) *http.Response {
		t.Helper()
		request, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cookie != nil {
			request.AddCookie(cookie)
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}, returned
}

// sessTakeOver answers on a hijacked connection.
func sessTakeOver(t *testing.T, connection net.Conn, buffered *bufio.ReadWriter) {
	t.Helper()
	defer connection.Close()
	if _, err := buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\ntaken"); err != nil {
		t.Error(err)
	}
	if err := buffered.Flush(); err != nil {
		t.Error(err)
	}
}

func TestSessionHijackSavesAChangedSessionFirst(t *testing.T) {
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
			"flush":                       {stored: true, act: func(s auth.Session) { _ = s.Flush() }},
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
				_, get, returned := sessServer(t, sessions, func(w http.ResponseWriter, r *http.Request) {
					test.act(SessionFromRequest(r))
					connection, buffered, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					if rows := sessRowCount(t, db); rows != test.rows {
						t.Errorf("rows at the hijack = %d, want %d", rows, test.rows)
					}
					sessTakeOver(t, connection, buffered)
					if _, err := w.Write([]byte("x")); !errors.Is(err, http.ErrHijacked) {
						t.Errorf("Write after a hijack = %v", err)
					}
				})
				response := get("/", cookie)
				if body := sessBody(t, response); body != "taken" || len(response.Cookies()) != 0 {
					t.Errorf("response = %q %v", body, response.Cookies())
				}
				<-returned
				if test.value != "" {
					if value, _ := sessValue(sessions, cookie, "cart"); value != test.value {
						t.Errorf("cart = %q, want %q", value, test.value)
					}
				}
				if warned := strings.Contains(logs.String(), "level=WARN"); warned != test.warns {
					t.Errorf("warning logged = %v, want %v: %q", warned, test.warns, logs.String())
				}
			})
		}
	})
}

func TestSessionHijackThatCannotSaveAnswersTheError(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		store.fail["update"] = errors.New("database is down")
		_, get, returned := sessServer(t, sessions, func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "lamp")
			w.WriteHeader(http.StatusSwitchingProtocols)
			if connection, _, err := http.NewResponseController(w).Hijack(); err == nil {
				t.Error("Hijack of a failed save succeeded")
				_ = connection.Close()
			}
		})
		response := get("/", cookie)
		if body := sessBody(t, response); response.StatusCode != http.StatusInternalServerError ||
			!strings.Contains(body, "session_unavailable") {
			t.Errorf("response = %d %q", response.StatusCode, body)
		}
		<-returned
	})
}

func TestSessionStatusSwitchingProtocolsIsHeldLikeAFinalStatus(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
		cookie := sessStored(t, sessions)
		server, _, returned := sessServer(t, sessions, func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "lamp")
			w.Header().Set("Upgrade", "example")
			w.Header().Set("Connection", "Upgrade")
			w.WriteHeader(http.StatusSwitchingProtocols)
			if _, err := w.Write([]byte("x")); !errors.Is(err, http.ErrBodyNotAllowed) {
				t.Errorf("Write of a held 101 = %v", err)
			}
			connection, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = connection.Close()
		})
		client, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		if _, err := io.WriteString(client, "GET / HTTP/1.1\r\nHost: example.com\r\nCookie: s="+cookie.Value+"\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		answer, err := io.ReadAll(client)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(answer), "HTTP/1.1 101 ") || !strings.Contains(string(answer), "Upgrade: example") ||
			strings.Contains(string(answer), "Set-Cookie") {
			t.Errorf("answer = %q", answer)
		}
		<-returned
		if value, _ := sessValue(sessions, cookie, "cart"); value != "lamp" {
			t.Errorf("cart = %q", value)
		}
	})
}

func TestSessionInformationalResponsesDoNotStartTheResponse(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))
		for name, changeFirst := range map[string]bool{"changed before": true, "changed after": false} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				server, _, _ := sessServer(t, sessions, func(w http.ResponseWriter, r *http.Request) {
					if changeFirst {
						SessionFromRequest(r).Put("cart", "book")
					}
					w.Header().Set("Link", "</app.css>; rel=preload")
					w.WriteHeader(http.StatusEarlyHints)
					SessionFromRequest(r).Put("cart", "lamp")
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, "page")
				})
				var informational []int
				ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
					Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
						informational = append(informational, code)
						return nil
					},
				})
				request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				response, err := server.Client().Do(request)
				if err != nil {
					t.Fatal(err)
				}
				body := sessBody(t, response)
				if !slices.Equal(informational, []int{http.StatusEarlyHints}) || response.StatusCode != http.StatusAccepted || body != "page" {
					t.Errorf("response = %v %d %q", informational, response.StatusCode, body)
				}
				// The change made after the hints still has its cookie.
				if len(response.Cookies()) != 1 || sessRowCount(t, db) != 1 {
					t.Errorf("cookies %v, rows %d", response.Cookies(), sessRowCount(t, db))
				}
			})
		}
	})
}

// sessBare is a response writer that can neither flush nor be hijacked.
type sessBare struct{ recorder *httptest.ResponseRecorder }

func (bare sessBare) Header() http.Header         { return bare.recorder.Header() }
func (bare sessBare) Write(p []byte) (int, error) { return bare.recorder.Write(p) }
func (bare sessBare) WriteHeader(status int)      { bare.recorder.WriteHeader(status) }

func TestSessionWriterOffersWhatTheWriterBelowOffers(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		sessions := sessNew(t, sessConfig(), sessPersistent(t, auth.NewBunStore(db)))

		// A writer that can do neither: nothing is saved early.
		recorder := httptest.NewRecorder()
		sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "book")
			controller := http.NewResponseController(w)
			if err := controller.Flush(); !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("Flush = %v", err)
			}
			if _, _, err := controller.Hijack(); !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("Hijack = %v", err)
			}
			if _, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
				t.Error("the writer can be unwrapped")
			}
			if sessRowCount(t, db) != 0 {
				t.Error("saved although nothing could be sent")
			}
		})).ServeHTTP(sessBare{recorder}, httptest.NewRequest(http.MethodGet, "/", nil))
		if sessRowCount(t, db) != 1 || len(recorder.Result().Cookies()) != 1 {
			t.Errorf("rows %d, cookies %v", sessRowCount(t, db), recorder.Result().Cookies())
		}

		// A server's writer: deadlines, full duplex and a flush before any write.
		release := make(chan struct{})
		letGoOn := sync.OnceFunc(func() { close(release) })
		_, get, returned := sessServer(t, sessions, func(w http.ResponseWriter, r *http.Request) {
			controller := http.NewResponseController(w)
			for name, err := range map[string]error{
				"SetReadDeadline":  controller.SetReadDeadline(time.Now().Add(time.Minute)),
				"SetWriteDeadline": controller.SetWriteDeadline(time.Now().Add(time.Minute)),
				"EnableFullDuplex": controller.EnableFullDuplex(),
			} {
				if err != nil {
					t.Errorf("%s = %v", name, err)
				}
			}
			SessionFromRequest(r).Put("stream", "1")
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Error("the writer is no http.Flusher")
				return
			}
			flusher.Flush()
			<-release
			_, _ = io.WriteString(w, "data")
		})
		// The response arrives, with its cookie, while the handler still waits.
		// Registered after the server, so it runs before the server is closed.
		defer letGoOn()
		response := get("/", nil)
		if len(response.Cookies()) != 1 {
			t.Errorf("cookies = %v", response.Cookies())
		}
		letGoOn()
		if body := sessBody(t, response); body != "data" {
			t.Errorf("body = %q", body)
		}
		<-returned
	})
}
