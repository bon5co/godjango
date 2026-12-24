package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestIsSafeRedirectRejectsLeadingSpaceSchemeRelative(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://app.example/accounts/login/", nil)
	for _, target := range []string{" //evil.example/phish", "   //evil.example"} {
		if IsSafeRedirect(request, target, nil, true) {
			t.Errorf("IsSafeRedirect(%q) = true, want false", target)
		}
	}
}

// view.Form posts with hx-post, so this is what a browser with JavaScript does
// on the built-in login page reached via /accounts/login/?next=%20//evil.example
func TestHTMXLoginAndSignupDoNotLeaveTheSite(t *testing.T) {
	forms := map[string]url.Values{
		"/accounts/login/": {"username": {"alice"}, "password": {"correct"}},
		"/accounts/signup/": {
			"username": {"mallory"}, "email": {"mallory@example.com"},
			"password1": {"long-enough-1"}, "password2": {"long-enough-1"},
		},
	}
	for path, form := range forms {
		t.Run(path, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			form.Set("csrf_token", fixture.csrfToken(t, "/accounts/login/"))
			form.Set("next", " //evil.example/phish")
			fixture.headers.Set("HX-Request", "true")
			response := fixture.postForm(t, path, form)
			response.Body.Close()
			// The value as received; net/http and XMLHttpRequest both strip
			// the surrounding whitespace of a header value, and htmx assigns
			// it to location.href.
			target := response.Header.Get("HX-Redirect")
			base := mustURL(t, "https://app.example/accounts/login/")
			resolved := base.ResolveReference(mustURL(t, target))
			if resolved.Host != "app.example" {
				t.Errorf("status %d HX-Redirect=%q: the browser navigates to %s, want to stay on app.example", response.StatusCode, target, resolved)
			}
		})
	}
}
