package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2/memstore"
)

func TestDocumentedCSRFStorageMatchesTheDefault(t *testing.T) {
	store := memstore.New()
	sessions, err := NewSessions(SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour}, store)
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"}) // as generated
	if err != nil {
		t.Fatal(err)
	}
	sessions.Middleware(csrf.Middleware(http.NotFoundHandler())).ServeHTTP(
		httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	stored, err := store.All()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("../docs/http-runtime.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) == 0 && strings.Contains(string(doc), "CSRF secrets live inside the server-side session.") {
		t.Error("docs say \"CSRF secrets live inside the server-side session.\" but the default stores nothing server-side")
	}
}
