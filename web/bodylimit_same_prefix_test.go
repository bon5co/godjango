package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBodyLimitsRefuseTwoSpellingsOfOnePrefix(t *testing.T) {
	for _, pair := range [][2]string{
		{"/api", "/api/"},
		{"/api", " /api"},
		{"/api/uploads", "/api//uploads"},
		{"/a/b", "/a/./b"},
		{"/", "//"},
	} {
		limits := BodyLimits{Default: 1, ByPrefix: map[string]int64{pair[0]: 2, pair[1]: 2}}
		err := limits.Validate()
		if err == nil {
			t.Errorf("Validate(%q, %q) = nil, want an error", pair[0], pair[1])
			continue
		}
		for _, prefix := range pair {
			if !strings.Contains(err.Error(), `"`+prefix+`"`) {
				t.Errorf("Validate(%q, %q) = %q, want both named", pair[0], pair[1], err)
			}
		}
	}
	distinct := BodyLimits{Default: 1, ByPrefix: map[string]int64{"/api": 2, "/api/v2": 3, "/apiary": 4, "/": 5}}
	if err := distinct.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// The server closes a connection whose body ran over the limit, also when other
// middleware has wrapped the response writer before the limit is set.
func TestAnOversizedStreamClosesTheConnectionBehindRecover(t *testing.T) {
	for name, limit := range map[string]Middleware{
		"BodyLimit":  BodyLimit(8),
		"BodyLimits": BodyLimits{Default: 8}.Middleware(),
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(Chain(http.HandlerFunc(
				func(response http.ResponseWriter, request *http.Request) {
					if _, err := io.ReadAll(request.Body); err != nil {
						response.WriteHeader(http.StatusRequestEntityTooLarge)
					}
				}), Recover(), limit))
			defer server.Close()
			// No declared length, so the reader is what stops the body.
			body := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", 64))}
			response, err := server.Client().Post(server.URL, "text/plain", body)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusRequestEntityTooLarge || !response.Close {
				t.Errorf("status %d, connection closed %v; want 413 and closed", response.StatusCode, response.Close)
			}
		})
	}
}
