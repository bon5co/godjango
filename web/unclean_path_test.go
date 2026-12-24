package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestOnlyACleanRoutedPathMatchesAPrefix(t *testing.T) {
	stateless := StatelessPaths{"/api"}
	limits := BodyLimits{Default: 100, ByPrefix: map[string]int64{"/api": 1000, "/small": 10}}
	for _, test := range []struct {
		// path is the decoded path, raw the form the client sent when it differs.
		path, raw string
		match     bool
	}{
		{path: "/api", match: true},
		{path: "/api/", match: true},
		{path: "/api/x/y", match: true},
		{path: "/api/..x/.y", match: true},
		{path: "/api/a b", match: true},
		{path: "/api/./x"},
		{path: "/api/x/."},
		{path: "/api/x/.."},
		{path: "/api//x"},
		{path: "//api/x"},
		{path: "/api/x//"},
		{path: "/x/../api"},
		{path: "/x/../api/y"},
		// An encoded slash is part of a segment, so this is one segment to the
		// router, also next to a character that should have been encoded.
		{path: "/api/x", raw: "/api%2Fx"},
		{path: "/api/x<", raw: "/api%2Fx<"},
		// The router reads this one as the client wrote it.
		{path: "/api/a|b", raw: "/api/a|b", match: true},
	} {
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		request.URL = &url.URL{Path: test.path, RawPath: test.raw}
		if got := stateless.Match(request); got != test.match {
			t.Errorf("Match(path %q raw %q) = %v, want %v", test.path, test.raw, got, test.match)
		}
		want := int64(100)
		if test.match {
			want = 1000
		}
		if got := siteLimitApplied(limits, request); got != want {
			t.Errorf("limit(path %q raw %q) = %d, want %d", test.path, test.raw, got, want)
		}
	}
}

func TestAnUncleanPathGetsTheDefaultLimitAlsoWhereThePrefixIsStricter(t *testing.T) {
	limits := BodyLimits{Default: 100, ByPrefix: map[string]int64{"/small": 10, "/": 50}}
	for path, want := range map[string]int64{
		"/small": 10, "/small/x": 10, "/other": 50,
		"/small/./x": 100, "/small//x": 100, "/x/../small": 100, "/other/.": 100,
	} {
		if got := limits.LimitFor(path); got != want {
			t.Errorf("LimitFor(%q) = %d, want %d", path, got, want)
		}
		request := httptest.NewRequest(http.MethodPost, "/", nil)
		request.URL = &url.URL{Path: path}
		if got := siteLimitApplied(limits, request); got != want {
			t.Errorf("limit(%q) = %d, want %d", path, got, want)
		}
	}
}

// siteLimitApplied is the limit the middleware holds the request to.
func siteLimitApplied(limits BodyLimits, request *http.Request) int64 {
	var applied int64
	limits.Reject = func(_ http.ResponseWriter, _ *http.Request, limit int64) { applied = limit }
	request.ContentLength = 1 << 30
	limits.Middleware()(http.NotFoundHandler()).ServeHTTP(httptest.NewRecorder(), request)
	return applied
}
