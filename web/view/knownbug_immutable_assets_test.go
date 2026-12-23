package view_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/web/view"
)

func TestIssue53ImmutableAssetsHaveContentAddressedURLs(t *testing.T) {
	knownbug.Expect(t, 53, "browsers will not revalidate after an upgrade")
	page := httptest.NewRecorder()
	if err := view.Render(page, httptest.NewRequest(http.MethodGet, "/", nil), view.RenderOptions{
		Title: "x", Content: templ.Raw("<p></p>"),
	}); err != nil {
		t.Fatal(err)
	}
	urls := regexp.MustCompile(`(?:src|href)="(/static/godjango/[^"]+)"`).FindAllStringSubmatch(page.Body.String(), -1)
	if len(urls) != 4 {
		t.Fatalf("assets in layout = %d", len(urls))
	}
	version := regexp.MustCompile(`\d+\.\d+\.\d+`)
	for _, match := range urls {
		asset := httptest.NewRecorder()
		view.Assets().ServeHTTP(asset, httptest.NewRequest(http.MethodGet, match[1], nil))
		if !strings.Contains(asset.Header().Get("Cache-Control"), "immutable") {
			continue
		}
		sum := sha256.Sum256(asset.Body.Bytes())
		if !version.MatchString(match[1]) && !strings.Contains(match[1], hex.EncodeToString(sum[:])[:8]) {
			t.Errorf("%s is served %q but its URL carries neither a version nor its content hash: browsers will not revalidate after an upgrade",
				match[1], asset.Header().Get("Cache-Control"))
		}
	}
}
