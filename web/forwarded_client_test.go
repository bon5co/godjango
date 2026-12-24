package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestRemoteIPReadsForwardedForFromTheRight(t *testing.T) {
	const peer = "10.0.0.2"
	for _, test := range []struct {
		name  string
		lines []string
		want  string
	}{
		{"address", []string{"203.0.113.9"}, "203.0.113.9"},
		{"address and port", []string{"203.0.113.9:5555"}, "203.0.113.9"},
		{"IPv6", []string{"2001:db8::7"}, "2001:db8::7"},
		{"bracketed IPv6", []string{"[2001:db8::7]"}, "2001:db8::7"},
		{"bracketed IPv6 and port", []string{"[2001:db8::7]:443"}, "2001:db8::7"},
		{"IPv4 in IPv6", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
		{"white space around an entry", []string{"198.51.100.1 ,  203.0.113.9  "}, "203.0.113.9"},
		{"trusted hops are passed over", []string{"198.51.100.1, 203.0.113.9, 10.0.0.7, 10.0.0.8:80"}, "203.0.113.9"},
		{"nearest untrusted hop wins", []string{"203.0.113.9, 198.51.100.1, 10.0.0.7"}, "198.51.100.1"},
		{"lines are one list", []string{"198.51.100.1", "203.0.113.9", "10.0.0.7"}, "203.0.113.9"},
		{"nothing left of the client is read", []string{"[,::, 1.2.3.4:x, 203.0.113.9, 10.0.0.7"}, "203.0.113.9"},
		{"no header", nil, peer},
		{"empty header", []string{""}, peer},
		{"unreadable last entry", []string{"203.0.113.9, unknown"}, peer},
		{"unreadable entry behind a trusted hop", []string{"203.0.113.9, unknown, 10.0.0.7"}, peer},
		{"empty last entry", []string{"203.0.113.9,"}, peer},
		{"bracketed IPv4", []string{"[203.0.113.9]"}, peer},
		{"half a bracket", []string{"[2001:db8::7"}, peer},
		{"host name", []string{"client.example:80"}, peer},
		{"port that is not one", []string{"203.0.113.9:70000"}, peer},
		{"every entry trusted", []string{"10.0.0.9, 10.0.0.7"}, peer},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := siteRemoteIP(TrustedProxyConfig{
				Networks: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
			}, peer+":39000", test.lines)
			if got != netip.MustParseAddr(test.want) {
				t.Errorf("RemoteIP = %s, want %s", got, test.want)
			}
		})
	}
}

func TestRemoteIPIgnoresForwardedForFromAnUntrustedPeer(t *testing.T) {
	got := siteRemoteIP(TrustedProxyConfig{
		Networks: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	}, "192.0.2.1:1234", []string{"203.0.113.9:80"})
	if got != netip.MustParseAddr("192.0.2.1") {
		t.Errorf("RemoteIP = %s, want the peer", got)
	}
}

func siteRemoteIP(config TrustedProxyConfig, peer string, forwarded []string) netip.Addr {
	var got netip.Addr
	handler := TrustedProxy(config)(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		got = RemoteIP(request)
	}))
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = peer
	for _, line := range forwarded {
		request.Header.Add("X-Forwarded-For", line)
	}
	handler.ServeHTTP(httptest.NewRecorder(), request)
	return got
}
