package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The host of a target is ASCII, and only the case of its letters is ignored.
func TestARedirectHostIsASCIIAndComparedByItsASCIILettersOnly(t *testing.T) {
	foldAllowed := []string{"Kiosk.Example", "b\u00fccher.example", "XN--BCHER-KVA.example", "[2001:DB8::1]:8443"}
	request := httptest.NewRequest(http.MethodGet, "https://Shop.Example:8443/accounts/login/", nil)
	for target, want := range map[string]bool{
		"https://shop.example:8443/":               true,
		"https://SHOP.EXAMPLE:8443/":               true,
		"https://kiosk.example/":                   true,
		"https://KIOSK.EXAMPLE/":                   true,
		"https://[2001:db8::1]:8443/":              true,
		"https://xn--bcher-kva.example/":           true,
		"https://Xn--Bcher-Kva.Example/":           true,
		"//xn--bcher-kva.example/":                 true,
		"https://kiosk.example/caf\u00e9?q=\u00fc": true,
		"/b\u00fccher/\u212a":                      true,
		"https://shop.example/":                    false,
		// U+212A is the Kelvin sign and U+017F the long s, which Unicode case
		// folding reads as "k" and "s".
		"https://\u212aiosk.example/":     false,
		"https://%E2%84%AAiosk.example/":  false,
		"https://kio\u017fk.example/":     false,
		"https://kio%C5%BFk.example/":     false,
		"https://\u017fhop.example:8443/": false,
		"https://k\u0130osk.example/":     false,
		// A host outside ASCII is not matched even by the same text.
		"https://b\u00fccher.example/":   false,
		"https://B\u00dcCHER.example/":   false,
		"https://b%C3%BCcher.example/":   false,
		"//b\u00fccher.example/":         false,
		"https://kiosk.example%80/":      false,
		"https://kiosk.example\u3002/":   false,
		"https://kiosk\uff0eexample/":    false,
		"https://xn--bcher-kva.invalid/": false,
	} {
		if got := IsSafeRedirect(request, target, foldAllowed, true); got != want {
			t.Errorf("IsSafeRedirect(%q) = %t, want %t", target, got, want)
		}
	}
}

func TestARequestHostOutsideASCIIMatchesNoTarget(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://shop.example/", nil)
	request.Host = "b\u00fccher.example"
	if IsSafeRedirect(request, "https://b\u00fccher.example/", nil, true) {
		t.Error("a target outside ASCII is followed")
	}
	if !IsSafeRedirect(request, "/basket", nil, true) {
		t.Error("a path of the site is refused")
	}
}
