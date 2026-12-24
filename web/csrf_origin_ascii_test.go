package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The Origin of an unsafe request names the request's host. Only the case of
// ASCII letters is ignored: U+212A, the Kelvin sign, is not "k" and U+017F, the
// long s, is not "s".
func TestTheCSRFOriginIsComparedByItsASCIILettersOnly(t *testing.T) {
	csrf, err := NewCSRF(CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := randomCSRFSecret()
	if err != nil {
		t.Fatal(err)
	}
	token, err := maskCSRF(secret)
	if err != nil {
		t.Fatal(err)
	}
	handler := csrf.Middleware(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	}))
	for _, test := range []struct {
		host, origin string
		want         int
	}{
		{"kiosk.example", "https://kiosk.example", http.StatusNoContent},
		{"Kiosk.Example", "https://KIOSK.example", http.StatusNoContent},
		// The same bytes are the same host, whatever they are.
		{"b\u00fccher.example", "https://b\u00fccher.example", http.StatusNoContent},
		{"b\u00fccher.example", "https://B\u00fcCHER.example", http.StatusNoContent},
		{"b\u00fccher.example", "https://b\u00dccher.example", http.StatusForbidden},
		{"kiosk.example", "https://\u212aiosk.example", http.StatusForbidden},
		{"kiosk.example", "https://%E2%84%AAiosk.example", http.StatusForbidden},
		{"kiosk.example", "https://kio\u017fk.example", http.StatusForbidden},
		{"\u212aiosk.example", "https://kiosk.example", http.StatusForbidden},
		{"kio\u017fk.example", "https://KIOSK.example", http.StatusForbidden},
		{"kiosk.example", "https://kiosk.example.invalid", http.StatusForbidden},
		{"kiosk.example", "https://kios.example", http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodPost, "https://kiosk.example/basket", nil)
		request.Host = test.host
		request.Header.Set("Origin", test.origin)
		request.Header.Set("X-CSRF-Token", token)
		request.AddCookie(&http.Cookie{Name: "godjango_csrf", Value: token})
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Errorf("Host %q, Origin %q = %d, want %d", test.host, test.origin, response.Code, test.want)
		}
	}
}
