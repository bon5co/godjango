package view_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bon5co/godjango/web/view"
)

func TestRenderSendsAFragmentOnlyWhereHTMXSwapsAPart(t *testing.T) {
	for name, test := range map[string]struct {
		header   map[string]string
		fragment bool
		pushed   bool
	}{
		"browser":         {header: map[string]string{}},
		"htmx":            {header: map[string]string{"HX-Request": "true"}, fragment: true, pushed: true},
		"boosted":         {header: map[string]string{"HX-Request": "true", "HX-Boosted": "true"}, pushed: true},
		"history restore": {header: map[string]string{"HX-Request": "true", "HX-History-Restore-Request": "true"}, pushed: true},
		"not boosted":     {header: map[string]string{"HX-Request": "true", "HX-Boosted": "false"}, fragment: true, pushed: true},
		"not of htmx":     {header: map[string]string{"HX-Boosted": "true"}},
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/books", nil)
			for header, value := range test.header {
				request.Header.Set(header, value)
			}
			response := httptest.NewRecorder()
			response.Header().Set("Vary", "Cookie")
			if err := view.Render(response, request, view.RenderOptions{
				Title: "Books", Content: view.Paragraph("shelf"), PushURL: "/books?page=2",
				Meta: view.Meta{Description: "A shelf of books."},
			}); err != nil {
				t.Fatal(err)
			}
			body := response.Body.String()
			if fragment := body == "<p>shelf</p>"; fragment != test.fragment {
				t.Errorf("fragment = %v, want %v: %s", fragment, test.fragment, body)
			}
			if !test.fragment {
				for _, part := range []string{"<!doctype html>", "<title>Books</title>", "A shelf of books.", `<main id="main"`} {
					if !strings.Contains(body, part) {
						t.Errorf("document lacks %q: %s", part, body)
					}
				}
			}
			if got := response.Header().Get("HX-Push-Url") != ""; got != test.pushed {
				t.Errorf("HX-Push-Url sent = %v, want %v", got, test.pushed)
			}
			want := "Cookie, HX-Request, HX-Boosted, HX-History-Restore-Request"
			if got := response.Header().Get("Vary"); got != want {
				t.Errorf("Vary = %q, want %q", got, want)
			}
		})
	}
}

// A whole document needs its head resolved, for a boosted request too.
func TestRenderRefusesABadHeadForABoostedRequest(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("HX-Request", "true")
	request.Header.Set("HX-Boosted", "true")
	response := httptest.NewRecorder()
	err := view.Render(response, request, view.RenderOptions{
		Title: "x", Content: view.Paragraph("x"), Meta: view.Meta{Canonical: "relative"},
	})
	if err == nil || response.Body.Len() != 0 {
		t.Fatalf("err = %v with body %q, want a refusal before any byte", err, response.Body.String())
	}
}
