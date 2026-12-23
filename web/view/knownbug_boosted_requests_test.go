package view_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/web/view"
)

// htmx sends these for view.Pagination (hx-boost="true") and for the back
// button after a history cache miss. Both swap the response in as the body.
func TestIssue59BoostedAndHistoryRestoreRequestsGetTheLayout(t *testing.T) {
	knownbug.Expect(t, 59, "<main> is gone from the swapped body")
	for _, header := range []string{"HX-Boosted", "HX-History-Restore-Request"} {
		request := httptest.NewRequest(http.MethodGet, "/books?page=2", nil)
		request.Header.Set("HX-Request", "true")
		request.Header.Set(header, "true")
		response := httptest.NewRecorder()
		if err := view.Render(response, request, view.RenderOptions{
			Title: "Books", Content: view.Page("Books", view.Paragraph("page two")),
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(response.Body.String(), `<main id="main"`) {
			t.Errorf("%s: <main> is gone from the swapped body: %s", header, response.Body.String())
		}
	}
}
