package web

import (
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

func issue67Get(t *testing.T, handler http.Handler) (int, string, error) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.Start()
	t.Cleanup(server.Close)
	response, err := server.Client().Get(server.URL)
	if err != nil {
		return 0, "", err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, string(body), err
}

func TestIssue67RecoverMustNotCompleteAnAbortedResponse(t *testing.T) {
	knownbug.Expect(t, 67, "client received a complete 200 response")
	for name, value := range map[string]any{
		"http.ErrAbortHandler":             http.ErrAbortHandler,
		"ordinary panic after first write": "boom",
	} {
		t.Run(name, func(t *testing.T) {
			status, body, err := issue67Get(t, Chain(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/csv")
				_, _ = io.WriteString(w, "id,amount\n1,10\n")
				_ = http.NewResponseController(w).Flush()
				panic(value)
			}), Recover()))
			if err == nil {
				t.Errorf("client received a complete %d response %q; want a transport error so the truncation is visible", status, body)
			}
		})
	}
}

// httputil.ReverseProxy panics with http.ErrAbortHandler when the upstream dies
// mid-body, precisely so that the client sees a broken response.
func TestIssue67TruncatedUpstreamIsNotServedAsComplete(t *testing.T) {
	knownbug.Expect(t, 67, "delivered as a complete 200 response")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buffer := make([]byte, 4096)
		_, _ = conn.Read(buffer)
		// One chunk, then the connection drops without the terminating chunk.
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n8\r\nhalf-a-f\r\n")
	}()
	upstream, err := url.Parse("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(upstream)
	proxy.ErrorLog = log.New(io.Discard, "", 0)
	status, body, err := issue67Get(t, Chain(proxy, Recover()))
	if err == nil {
		t.Errorf("truncated upstream body delivered as a complete %d response %q", status, body)
	}
}
