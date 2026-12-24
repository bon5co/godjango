package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alexedwards/scs/v2/memstore"
)

func TestSessionFromRequestWithAndWithoutASession(t *testing.T) {
	if session := SessionFromRequest(nil); session != nil {
		t.Errorf("of no request = %#v", session)
	}
	if session := SessionFromRequest(httptest.NewRequest(http.MethodGet, "/", nil)); session != nil {
		t.Errorf("without the middleware = %#v", session)
	}
	sessions := sessNew(t, sessConfig(), memstore.NewWithCleanupInterval(0))
	response := sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) {
		if SessionFromRequest(r) == nil {
			t.Error("behind the middleware = nil")
		}
	}, nil)
	if response.Code != http.StatusOK {
		t.Errorf("status = %d", response.Code)
	}

	guarded := Authentication(&fakeAuthBackend{}, []byte("secret"))(http.NotFoundHandler())
	response = httptest.NewRecorder()
	guarded.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "session_unavailable") {
		t.Errorf("Authentication without sessions = %d %s", response.Code, response.Body.String())
	}
}

// The same middleware twice on one path loads, saves and answers once.
func TestSessionMiddlewareTwiceOnOnePathActsOnce(t *testing.T) {
	sessions := sessNew(t, sessConfig(), memstore.NewWithCleanupInterval(0))
	cookie := sessStored(t, sessions)
	for name, stored := range map[string]*http.Cookie{"a new session": nil, "a stored one": cookie} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		if stored != nil {
			request.AddCookie(stored)
		}
		inner := sessions.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			SessionFromRequest(r).Put("cart", "lamp")
		}))
		sessions.Middleware(inner).ServeHTTP(response, request)
		want := 0
		if stored == nil {
			want = 1
		}
		if response.Code != http.StatusOK || len(sessCookies(response)) != want {
			t.Errorf("%s = %d %v, want %d cookies", name, response.Code, sessCookies(response), want)
		}
	}
	if value, _ := sessValue(sessions, cookie, "cart"); value != "lamp" {
		t.Errorf("cart = %q", value)
	}
}
