package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestClientPrependedEntryCannotChangeRemoteIP(t *testing.T) {
	configs := map[string]TrustedProxyConfig{
		"Networks":     {Networks: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}},
		"TrustAnyPeer": {TrustAnyPeer: true},
	}
	// Each value is one header line as the app receives it after a proxy
	// appended the real client, 203.0.113.9, to what the client sent.
	sent := [][]string{
		{"unknown, 203.0.113.9"},
		{"198.51.100.7:4444, 203.0.113.9"},
		{"junk", "203.0.113.9"},
		{", 203.0.113.9"},
	}
	want := netip.MustParseAddr("203.0.113.9")
	for name, config := range configs {
		for _, lines := range sent {
			var got netip.Addr
			handler := TrustedProxy(config)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = RemoteIP(r)
			}))
			request := httptest.NewRequest(http.MethodGet, "/admin/", nil)
			request.RemoteAddr = "10.0.0.2:39000" // the reverse proxy
			for _, line := range lines {
				request.Header.Add("X-Forwarded-For", line)
			}
			handler.ServeHTTP(httptest.NewRecorder(), request)
			if got != want {
				t.Errorf("%s X-Forwarded-For=%q: RemoteIP = %s, want %s", name, lines, got, want)
			}
		}
	}
}
