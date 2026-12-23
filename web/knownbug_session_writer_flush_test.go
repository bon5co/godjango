package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"
	"github.com/bon5co/godjango/internal/knownbug"
)

func issue78Server(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	sessions, err := NewSessions(SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour}, memstore.New())
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(sessions.Middleware(handler))
	t.Cleanup(server.Close)
	return server
}

func TestIssue78EarlyFlushKeepsTheSessionCookie(t *testing.T) {
	knownbug.Expect(t, 78, "no Set-Cookie reached the client")
	server := issue78Server(t, func(w http.ResponseWriter, r *http.Request) {
		SessionFromRequest(r).Put("stream", "42")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, "data: hello\n\n")
	})
	response, err := http.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if len(response.Cookies()) == 0 {
		t.Error("session was written but no Set-Cookie reached the client")
	}
}
