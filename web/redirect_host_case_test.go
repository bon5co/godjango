package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestARedirectHostIsNotFoldedIntoAnother(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://shopping.com/accounts/login/", nil)
	if !IsSafeRedirect(request, "https://SHOPPING.com/", nil, true) {
		t.Error("the site's own host in capitals is refused")
	}
	for _, target := range []string{"https://shopp\u0130ng.com/", "//shopp\u0130ng.com/", "https://shopp%C4%B0ng.com/"} {
		if IsSafeRedirect(request, target, nil, false) {
			t.Errorf("IsSafeRedirect(%q) = true on shopping.com, another domain", target)
		}
		if IsSafeRedirect(request, target, []string{"shopping.com"}, false) {
			t.Errorf("IsSafeRedirect(%q) = true with shopping.com allowed", target)
		}
	}
}
