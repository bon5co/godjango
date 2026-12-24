package view_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web/view"
)

var keepAssetNames = []string{"godjango.css", "godjango.js", "htmx-2.0.9.min.js", "alpine-3.15.12.min.js"}

func keepAsset(method, address string, ifNoneMatch ...string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, address, nil)
	for _, value := range ifNoneMatch {
		request.Header.Add("If-None-Match", value)
	}
	response := httptest.NewRecorder()
	view.Assets().ServeHTTP(response, request)
	return response
}

func TestAssetURLNamesTheContentItServes(t *testing.T) {
	for _, name := range keepAssetNames {
		address := view.AssetURL(name)
		if !strings.HasPrefix(address, "/static/godjango/") || !strings.HasSuffix(address, "/"+name) {
			t.Fatalf("AssetURL(%q) = %q", name, address)
		}
		response := keepAsset(http.MethodGet, address)
		if response.Code != http.StatusOK {
			t.Fatalf("%s status = %d", address, response.Code)
		}
		if got := response.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("%s Cache-Control = %q", address, got)
		}
		sum := sha256.Sum256(response.Body.Bytes())
		if !strings.Contains(address, "/"+hex.EncodeToString(sum[:])[:16]+"/") {
			t.Errorf("%s does not carry the hash of what it serves", address)
		}
		fixed := keepAsset(http.MethodGet, "/static/godjango/"+name)
		if fixed.Body.String() != response.Body.String() {
			t.Errorf("%s: the fixed address serves something else", name)
		}
		for _, header := range []string{"ETag", "Content-Type", "Content-Length"} {
			if got, want := fixed.Header().Get(header), response.Header().Get(header); got == "" || got != want {
				t.Errorf("%s %s = %q at the fixed address, %q at the hashed one", name, header, got, want)
			}
		}
	}
	for _, unknown := range []string{"", "unknown.js", "assets/godjango.js"} {
		if got := view.AssetURL(unknown); got != "" {
			t.Errorf("AssetURL(%q) = %q, want nothing", unknown, got)
		}
	}
}

func TestOnlyTheAddressOfTheContentIsAnswered(t *testing.T) {
	address := view.AssetURL("godjango.js")
	stale := "/static/godjango/0123456789abcdef/godjango.js"
	for _, path := range []string{
		stale,
		strings.Replace(address, "/godjango.js", "/godjango.css", 1),
		strings.Replace(address, "/godjango.js", "//godjango.js", 1),
		address + "/",
	} {
		if response := keepAsset(http.MethodGet, path); response.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", path, response.Code)
		}
	}
	if response := keepAsset(http.MethodPost, address); response.Code != http.StatusNotFound {
		t.Errorf("POST status = %d, want 404", response.Code)
	}
	head := keepAsset(http.MethodHead, address)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
		t.Errorf("HEAD = %d with %d bytes and length %q", head.Code, head.Body.Len(), head.Header().Get("Content-Length"))
	}
}

func TestFixedAssetAddressesAreRevalidated(t *testing.T) {
	const path = "/static/godjango/godjango.css"
	first := keepAsset(http.MethodGet, path)
	if got := first.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	etag := first.Header().Get("ETag")
	for name, matching := range map[string][]string{
		"exact":          {etag},
		"weak":           {"W/" + etag},
		"in a list":      {`"other", ` + etag + `, "more"`},
		"weak in a list": {`"other",W/` + etag},
		"second line":    {`"other"`, etag},
		"any":            {"*"},
	} {
		response := keepAsset(http.MethodGet, path, matching...)
		if response.Code != http.StatusNotModified || response.Body.Len() != 0 {
			t.Errorf("%s: status = %d with %d bytes, want 304", name, response.Code, response.Body.Len())
		}
		if response.Header().Get("Cache-Control") != "no-cache" || response.Header().Get("ETag") != etag {
			t.Errorf("%s: 304 headers = %v", name, response.Header())
		}
	}
	for name, other := range map[string]string{
		"another tag":   `"other"`,
		"empty":         "",
		"without quote": strings.Trim(etag, `"`),
		"cut short":     etag[:len(etag)-2] + `"`,
	} {
		if response := keepAsset(http.MethodGet, path, other); response.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", name, response.Code)
		}
	}
}

func TestLayoutLinksEveryAssetByItsContent(t *testing.T) {
	page := httptest.NewRecorder()
	if err := view.Layout(view.Document{Title: "x"}, templ.NopComponent).Render(context.Background(), page); err != nil {
		t.Fatal(err)
	}
	body := page.Body.String()
	for _, name := range keepAssetNames {
		if !strings.Contains(body, `"`+view.AssetURL(name)+`"`) {
			t.Errorf("layout does not link %s: %s", view.AssetURL(name), body)
		}
		if strings.Contains(body, `"/static/godjango/`+name+`"`) {
			t.Errorf("layout links the fixed address of %s", name)
		}
	}
}

// htmx is told not to inject its indicator styles from the framework's script,
// so that the htmx-config meta element, of which htmx reads only the first,
// stays the application's.
func TestIndicatorRulesAreShippedAndHTMXToldNotToInjectThem(t *testing.T) {
	script := keepAsset(http.MethodGet, view.AssetURL("godjango.js")).Body.String()
	if !strings.Contains(script, "window.htmx.config.includeIndicatorStyles = false;") {
		t.Error("godjango.js leaves htmx injecting a style element")
	}
	style := keepAsset(http.MethodGet, view.AssetURL("godjango.css")).Body.String()
	for _, rule := range []string{
		".htmx-indicator {\n  opacity: 0;\n  visibility: hidden;\n}",
		".htmx-request .htmx-indicator,\n.htmx-request.htmx-indicator {\n  opacity: 1;\n  visibility: visible;",
	} {
		if !strings.Contains(style, rule) {
			t.Errorf("godjango.css lacks %q", rule)
		}
	}
	page := httptest.NewRecorder()
	if err := view.Layout(view.Document{}, templ.NopComponent).Render(context.Background(), page); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page.Body.String(), "htmx-config") {
		t.Errorf("layout takes the htmx-config meta element: %s", page.Body.String())
	}
}
