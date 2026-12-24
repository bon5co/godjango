package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type downStore struct{}

func (downStore) Delete(string) error               { return nil }
func (downStore) Find(string) ([]byte, bool, error) { return nil, false, nil }
func (downStore) Commit(string, []byte, time.Time) error {
	return errors.New("database is down")
}

func TestFailedCommitWritesOnlyTheError(t *testing.T) {
	sessions, err := NewSessions(SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour}, downStore{})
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
