package view_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/web/view"
)

// htmx hides .htmx-indicator elements with a <style> element it injects at load
// (includeIndicatorStyles defaults to true). default-src 'self' blocks that.
func TestIssue80IndicatorStylesWorkUnderTheDefaultPolicy(t *testing.T) {
	knownbug.Expect(t, 80, "no .htmx-indicator rule")
	get := func(path string) string {
		response := httptest.NewRecorder()
		view.Assets().ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		return response.Body.String()
	}
	if !strings.Contains(get("/static/godjango/htmx-2.0.9.min.js"), "includeIndicatorStyles:true") {
		t.Skip("htmx no longer injects indicator styles by default")
	}
	if !strings.Contains(get("/static/godjango/godjango.css"), ".htmx-indicator") {
		t.Error("godjango.css has no .htmx-indicator rule to replace the blocked inline style: indicators are visible all the time")
	}
}
