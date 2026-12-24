package web_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/web"
)

var turnSeal = []byte("sealed:")

// turnSealedStore wraps the store through a SaveSession of its own: it seals
// the session data on the way in and writes the row itself, so it never calls
// an embedded SaveSession.
type turnSealedStore struct {
	*auth.BunStore
	saves *int
}

func (store turnSealedStore) SaveSession(ctx context.Context, session auth.StoredSession) error {
	*store.saves++
	session.Data = append(append([]byte(nil), turnSeal...), session.Data...)
	return nil
}

// SaveSession is not a method of the store's interface, so such a wrapper
// compiles. It must be refused; storing the data unsealed and saying nothing is
// the one wrong answer.
func TestAWrapperThatOverridesSaveSessionIsNotBypassed(t *testing.T) {
	db := testdb.SQLite(t, auth.App)
	saves := 0
	store, err := web.NewSessionStore(turnSealedStore{BunStore: auth.NewBunStore(db), saves: &saves})
	if err != nil {
		return // refused
	}
	sessions, err := web.NewSessions(web.SessionConfig{CookieName: "session", Lifetime: time.Hour}, store)
	if err != nil {
		return
	}
	handler := sessions.Middleware(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		web.SessionFromRequest(request).Put("card", "4242")
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	var data []byte
	if err := db.Bun().QueryRowContext(context.Background(), "SELECT data FROM auth_sessions").Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, turnSeal) {
		t.Errorf("the row was written without the wrapper (SaveSession calls: %d), readable as stored: %t", saves, bytes.Contains(data, []byte("4242")))
	}
}
