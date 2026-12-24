package view_test

import (
	"context"
	"html"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web/view"
)

const keepHarmlessAddress = "about:invalid#TemplFailedSanitizationURL"

// keepLinkComponents are every component that takes an address from its
// caller.
func keepLinkComponents(address string) map[string]templ.Component {
	return map[string]templ.Component{
		"Link":         view.Link(address, "label"),
		"LinkWithNote": view.LinkWithNote(address, "label", "note"),
		"Pagination": view.Pagination(view.PaginationData{
			Current: 1, Total: 2, URL: func(int) string { return address },
		}),
	}
}

func keepHrefs(t *testing.T, component templ.Component) []string {
	t.Helper()
	var out strings.Builder
	if err := component.Render(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	var hrefs []string
	for _, part := range strings.Split(out.String(), `href="`)[1:] {
		value, _, _ := strings.Cut(part, `"`)
		hrefs = append(hrefs, html.UnescapeString(value))
	}
	if len(hrefs) == 0 {
		t.Fatalf("no link in %s", out.String())
	}
	return hrefs
}

func TestLinkComponentsWriteOnlyWebMailPhoneAndRelativeAddresses(t *testing.T) {
	for _, address := range []string{
		"http://example.com/a", "https://example.com/a?b=c#d", "HTTPS://example.com/",
		"mailto:alice@example.com", "MailTo:alice@example.com", "tel:+66-2-000-0000",
		"/o/acme/", "members/", "../up", "?page=2", "#top", "", "//example.com/a",
		"/a:b", "?sort=name:asc", "#note:1", "./javascript:not-a-scheme",
		":no-scheme", "1a:not-a-scheme", "a b:not-a-scheme", "ärger:not-a-scheme",
	} {
		for name, component := range keepLinkComponents(address) {
			for _, href := range keepHrefs(t, component) {
				if href != address {
					t.Errorf("%s changed %q into %q", name, address, href)
				}
			}
		}
	}
	for _, address := range []string{
		"javascript:alert(1)", "JavaScript:alert(1)", " javascript:alert(1)",
		"\x01\x00 javascript:alert(1)", "java\tscript:alert(1)", "java\nscri\rpt:alert(1)",
		"data:text/html,<p>x</p>", "vbscript:x", "file:///etc/passwd",
		"ftp://example.com/", "ftps://example.com/", "about:blank", "blob:https://example.com/1",
		"https+x:y", "web+thing:y", "h2.c-d:y",
	} {
		for name, component := range keepLinkComponents(address) {
			for _, href := range keepHrefs(t, component) {
				if href != keepHarmlessAddress {
					t.Errorf("%s wrote %q for %q", name, href, address)
				}
			}
		}
	}
}
