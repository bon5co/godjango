package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestIsSafeRedirectWhiteSpaceAndControlCharacters(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://app.example/accounts/login/", nil)
	for _, target := range []string{
		" /account", "/account ", "\t/account", "/account\t", "/account\n", "\u00a0/account",
		"/account\u3000", "/acc\x00ount", "/acc\rount", "/acc\nount", "/acc\tount", "/account\x7f",
		"/acc\u0085ount", "https://app.example/a\x1fb", "/path\\more", " https://app.example/",
	} {
		if IsSafeRedirect(request, target, nil, true) {
			t.Errorf("IsSafeRedirect(%q) = true, want false", target)
		}
	}
	for _, target := range []string{
		"/", "/account", "/a b", "/search?q=%20go", "/search?q=a b#top", "/café",
		"https://app.example/account", "https://other.example/account",
	} {
		if !IsSafeRedirect(request, target, []string{"other.example"}, true) {
			t.Errorf("IsSafeRedirect(%q) = false, want true", target)
		}
	}
}

func TestSignInAndSignUpRefuseANextWithWhiteSpaceAroundIt(t *testing.T) {
	for _, htmx := range []bool{false, true} {
		for _, next := range []string{"/dashboard ", " /dashboard", "/\tdashboard", "  //evil.example/x"} {
			for path, form := range map[string]url.Values{
				"/accounts/login/": {"username": {"alice"}, "password": {"correct"}},
				"/accounts/signup/": {
					"username": {"mallory"}, "email": {"mallory@example.com"},
					"password1": {"long-enough-1"}, "password2": {"long-enough-1"},
				},
			} {
				fixture := newAuthHTTPFixture(t)
				form.Set("csrf_token", fixture.csrfToken(t, "/accounts/login/"))
				form.Set("next", next)
				header, status := "Location", http.StatusSeeOther
				if htmx {
					fixture.headers.Set("HX-Request", "true")
					header, status = "HX-Redirect", http.StatusNoContent
				}
				response := fixture.postForm(t, path, form)
				response.Body.Close()
				if response.StatusCode != status || response.Header.Get(header) != "/" {
					t.Errorf("%s next=%q htmx=%v: status %d %s=%q, want %d and \"/\"",
						path, next, htmx, response.StatusCode, header, response.Header.Get(header), status)
				}
			}
		}
	}
}
