package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

func issue70Serve(handler http.Handler, request *http.Request) (status int, panicked any) {
	response := httptest.NewRecorder()
	defer func() {
		panicked = recover()
		status = response.Code
	}()
	handler.ServeHTTP(response, request)
	return
}

func TestIssue70SessionFromRequestIsNilWithoutSessionMiddleware(t *testing.T) {
	knownbug.Expect(t, 70, "(non-nil interface), want nil")
	if session := SessionFromRequest(httptest.NewRequest(http.MethodGet, "/api/x", nil)); session != nil {
		t.Errorf("SessionFromRequest = %#v (non-nil interface), want nil", session)
	}
}

// A handler mounted both inside and outside a stateless prefix.
func TestIssue70NilCheckedSessionUseDoesNotPanicUnderAStatelessPrefix(t *testing.T) {
	knownbug.Expect(t, 70, "invalid memory address or nil pointer dereference")
	sessions := func(next http.Handler) http.Handler { return next }
	handler := StatelessPaths{"/api"}.Exempt(sessions)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if session := SessionFromRequest(r); session != nil {
			session.Get("theme")
		}
	}))
	if _, panicked := issue70Serve(handler, httptest.NewRequest(http.MethodGet, "/api/x", nil)); panicked != nil {
		t.Errorf("panic: %v", panicked)
	}
}

func TestIssue70AuthenticationWithoutSessionsAnswersSessionUnavailable(t *testing.T) {
	knownbug.Expect(t, 70, "want the 500 session_unavailable")
	handler := Authentication(&fakeAuthBackend{}, []byte("secret"))(http.NotFoundHandler())
	status, panicked := issue70Serve(handler, httptest.NewRequest(http.MethodGet, "/", nil))
	if panicked != nil || status != http.StatusInternalServerError {
		t.Errorf("status=%d panic=%v, want the 500 session_unavailable the guard is written for", status, panicked)
	}
}
