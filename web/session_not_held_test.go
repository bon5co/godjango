package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

func TestSessionUnchangedResponseStartsAtOnce(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		cookie := sessStored(t, sessions)
		for name, start := range map[string]func(w http.ResponseWriter){
			"WriteHeader": func(w http.ResponseWriter) { w.WriteHeader(http.StatusAccepted) },
			"Write":       func(w http.ResponseWriter) { _, _ = io.WriteString(w, "page") },
			"Flush":       func(w http.ResponseWriter) { w.(http.Flusher).Flush() },
		} {
			store.taken()
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.AddCookie(cookie)
			response := httptest.NewRecorder()
			response.Code = 0
			sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start(w)
				if response.Code == 0 && !response.Flushed && response.Body.Len() == 0 {
					t.Errorf("%s: the response was held", name)
				}
				// A change made now does not hold what follows.
				SessionFromRequest(r).Put("cart", name)
				_, _ = io.WriteString(w, " more")
				if !strings.HasSuffix(response.Body.String(), " more") {
					t.Errorf("%s: a later write was held", name)
				}
				if got := store.taken(); !slices.Equal(got, []string{"find"}) {
					t.Errorf("%s: calls before the handler returned = %v", name, got)
				}
			})).ServeHTTP(response, request)
			if got := store.taken(); !slices.Equal(got, []string{"update"}) {
				t.Errorf("%s: calls after the handler returned = %v", name, got)
			}
			if value, _ := sessValue(sessions, cookie, "cart"); value != name {
				t.Errorf("cart = %q, want %q", value, name)
			}
		}
	})
}

// With the only connection of the database taken, the save gives up.
func TestSessionSaveDoesNotWaitForAConnectionForever(t *testing.T) {
	db := testdb.SQLite(t, auth.App)
	sessions := sessNew(t, sessConfig(), sessPersistent(t, sessNewCounting(db)))
	cookie := sessStored(t, sessions)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	sessions.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SessionFromRequest(r).Put("cart", "lamp")
		tx, err := db.Bun().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := http.NewResponseController(w).Flush(); err == nil {
			t.Error("the save succeeded without a connection")
		}
	})).ServeHTTP(response, request)
	if ctx.Err() != nil {
		t.Fatal("the save waited as long as the request lasted")
	}
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "session_unavailable") {
		t.Errorf("response = %d %q", response.Code, response.Body.String())
	}
}
