package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

func TestIssue71LimitDoesNotDependOnMapOrder(t *testing.T) {
	knownbug.Expect(t, 71, "different answers across 200 server starts")
	limits := BodyLimits{Default: 1 << 20, ByPrefix: map[string]int64{"/api": 4, "/api/": 1 << 10}}
	if err := limits.Validate(); err != nil {
		return // refusing the ambiguous configuration is a correct answer
	}
	seen := map[int]int{}
	for range 200 {
		response := httptest.NewRecorder()
		limits.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		})).ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader("0123456789")))
		seen[response.Code]++
	}
	if len(seen) != 1 {
		t.Errorf("same configuration, same request, different answers across 200 server starts: %v", seen)
	}
}
