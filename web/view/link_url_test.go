package view_test

import (
	"context"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/bon5co/godjango/web/view"
)

func TestLinkComponentsDoNotEmitScriptURLs(t *testing.T) {
	const hostile = "javascript:alert(document.cookie)"
	for name, component := range map[string]templ.Component{
		"Link":       view.Link(hostile, "website"),
		"Pagination": view.Pagination(view.PaginationData{Current: 1, Total: 2, URL: func(int) string { return hostile }}),
	} {
		var out strings.Builder
		if err := component.Render(context.Background(), &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), `href="javascript:`) {
			t.Errorf("%s rendered %s", name, out.String())
		}
	}
}
