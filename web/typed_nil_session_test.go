package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func serveRecovering(handler http.Handler, request *http.Request) (status int, panicked any) {
	response := httptest.NewRecorder()
	defer func() {
		panicked = recover()
		status = response.Code
	}()
	handler.ServeHTTP(response, request)
	return
}

func TestSessionFromRequestIsNilWithoutSessionMiddleware(t *testing.T) {
	if session := SessionFromRequest(httptest.NewRequest(http.MethodGet, "/api/x", nil)); session != nil {
		t.Errorf("SessionFromRequest = %#v (non-nil interface), want nil", session)
	}
}

// A handler mounted both inside and outside a stateless prefix.
func TestNilCheckedSessionUseDoesNotPanicUnderAStatelessPrefix(t *testing.T) {
	sessions := func(next http.Handler) http.Handler { return next }
	handler := StatelessPaths{"/api"}.Exempt(sessions)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if session := SessionFromRequest(r); session != nil {
			session.Get("theme")
		}
	}))
	if _, panicked := serveRecovering(handler, httptest.NewRequest(http.MethodGet, "/api/x", nil)); panicked != nil {
		t.Errorf("panic: %v", panicked)
	}
}

func TestAuthenticationWithoutSessionsAnswersSessionUnavailable(t *testing.T) {
	handler := Authentication(&fakeAuthBackend{}, []byte("secret"))(http.NotFoundHandler())
	status, panicked := serveRecovering(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	if panicked != nil || status != http.StatusInternalServerError {
		t.Errorf("status=%d panic=%v, want the 500 session_unavailable the guard is written for", status, panicked)
	}
}
