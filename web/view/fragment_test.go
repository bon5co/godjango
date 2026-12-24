package view_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bon5co/godjango/web/view"
)

func TestWantsFragmentOnlyWhenHTMXSwapsAPart(t *testing.T) {
	for name, test := range map[string]struct {
		header http.Header
		want   bool
	}{
		"browser":                 {http.Header{}, false},
		"htmx":                    {http.Header{"Hx-Request": {"true"}}, true},
		"boosted":                 {http.Header{"Hx-Request": {"true"}, "Hx-Boosted": {"true"}}, false},
		"history restore":         {http.Header{"Hx-Request": {"true"}, "Hx-History-Restore-Request": {"true"}}, false},
		"boosted is not true":     {http.Header{"Hx-Request": {"true"}, "Hx-Boosted": {"false"}}, true},
		"boosted but not of htmx": {http.Header{"Hx-Boosted": {"true"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.Header = test.header
			if got := view.WantsFragment(request); got != test.want {
				t.Errorf("WantsFragment = %v, want %v", got, test.want)
			}
		})
	}
	if view.WantsFragment(nil) {
		t.Error("WantsFragment(nil) = true")
	}
}
