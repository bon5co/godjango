package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// chi routes the raw path; the middleware classify the cleaned one.
func TestClassificationFollowsTheRoutedPath(t *testing.T) {
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, "comments handler read "+string(body))
	}
	post := func(middleware Middleware, path string) *httptest.ResponseRecorder {
		router := chi.NewRouter()
		router.Use(middleware)
		router.Post("/comments/*", handler)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, strings.NewReader("0123456789abcdef")))
		return response
	}
	// No CSRF token is sent: the /comments/* handler must not run.
	if response := post(StatelessPaths{"/static"}.Exempt(csrf.Middleware), "/comments/../static"); response.Code != http.StatusForbidden {
		t.Errorf("CSRF skipped: POST /comments/../static = %d %q, want 403", response.Code, response.Body.String())
	}
	// 16 bytes to a route whose limit is 8.
	limits := BodyLimits{Default: 8, ByPrefix: map[string]int64{"/api/uploads": 1 << 20}}.Middleware()
	if response := post(limits, "/comments/../api/uploads"); response.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("limit raised: POST /comments/../api/uploads = %d %q, want 413", response.Code, response.Body.String())
	}
}
