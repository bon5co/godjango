package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/internal/knownbug"
)

type issue78Store struct{}

func (issue78Store) Delete(string) error               { return nil }
func (issue78Store) Find(string) ([]byte, bool, error) { return nil, false, nil }
func (issue78Store) Commit(string, []byte, time.Time) error {
	return errors.New("database is down")
}

func TestIssue78FailedCommitWritesOnlyTheError(t *testing.T) {
	knownbug.Expect(t, 78, "want the 500 session_unavailable body alone")
	sessions, err := NewSessions(SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour}, issue78Store{})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SessionFromRequest(r).Put("cart", "book")
		_, _ = io.WriteString(w, "<h1>order placed</h1>")
	})).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "order placed") {
		t.Errorf("status %d body %q, want the 500 session_unavailable body alone", response.Code, response.Body.String())
	}
}
