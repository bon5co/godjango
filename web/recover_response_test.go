package web

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func TestRecoverDropsTheHeadersOfThePageThatWasNotSent(t *testing.T) {
	gone := []string{
		"Content-Length", "Content-Encoding", "Content-Disposition", "Content-Range", "ETag",
		"Last-Modified", "Cache-Control", "Expires", "Location", "HX-Redirect", "HX-Trigger",
		"HX-Push-Url", "HX-Anything",
	}
	handler := Chain(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		for _, name := range gone {
			response.Header().Set(name, "1")
		}
		// Spellings Header.Del does not find.
		response.Header()["ETag"] = []string{"2"}
		response.Header()["HX-Refresh"] = []string{"true"}
		response.Header()["location"] = []string{"/x"}
		response.Header().Set("Set-Cookie", "a=b")
		response.Header().Set("Content-Type", "text/csv")
		panic("boom")
	}), RequestID(), Recover(), SecurityHeaders(SecurityHeadersConfig{HTTPS: true}))
	siteCaptureLog(t)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))

	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "internal_error") {
		t.Fatalf("status %d body %q", response.Code, response.Body.String())
	}
	for name := range response.Header() {
		for _, unwanted := range append(gone, "HX-Refresh") {
			if strings.EqualFold(name, unwanted) {
				t.Errorf("header %s is still set", name)
			}
		}
	}
	for _, name := range []string{
		"X-Request-Id", "Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options",
		"X-Frame-Options", "Permissions-Policy", "Strict-Transport-Security", "Set-Cookie",
	} {
		if response.Header().Get(name) == "" {
			t.Errorf("header %s is gone", name)
		}
	}
	if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q", got)
	}
}

// However a response was started, a later panic has to break it.
func TestRecoverBreaksAResponseThatHasStarted(t *testing.T) {
	for name, start := range map[string]func(http.ResponseWriter){
		"WriteHeader": func(response http.ResponseWriter) { response.WriteHeader(http.StatusOK) },
		"Write":       func(response http.ResponseWriter) { _, _ = response.Write([]byte("part")) },
		"empty Write": func(response http.ResponseWriter) { _, _ = response.Write(nil) },
		"Flush":       func(response http.ResponseWriter) { response.(http.Flusher).Flush() },
		"ResponseController": func(response http.ResponseWriter) {
			_ = http.NewResponseController(response).Flush()
		},
		"short copy": func(response http.ResponseWriter) {
			_, _ = io.Copy(response, struct{ io.Reader }{strings.NewReader("part")})
		},
		"long copy": func(response http.ResponseWriter) {
			_, _ = io.Copy(response, struct{ io.Reader }{strings.NewReader(strings.Repeat("x", 70_000))})
		},
		"copy whose reader panics": func(response http.ResponseWriter) {
			_, _ = io.Copy(response, io.MultiReader(strings.NewReader("part"), sitePanickingReader{}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			logged := siteCaptureLog(t)
			status, body, err := getFrom(t, Chain(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				start(response)
				panic("boom after the start")
			}), Recover()))
			if err == nil {
				t.Errorf("the client received a complete %d response of %d bytes", status, len(body))
			}
			if name != "copy whose reader panics" && !strings.Contains(logged.String(), "boom after the start") {
				t.Errorf("log = %q", logged.String())
			}
			if strings.Count(logged.String(), "level=ERROR") != 1 || !strings.Contains(logged.String(), "stack=") {
				t.Errorf("log = %q, want one error record with the stack", logged.String())
			}
		})
	}
}

func TestRecoverAnswers500WhileNothingHasBeenSent(t *testing.T) {
	for name, before := range map[string]func(http.ResponseWriter){
		"nothing": func(http.ResponseWriter) {},
		"early hints": func(response http.ResponseWriter) {
			response.WriteHeader(http.StatusEarlyHints)
		},
		"copy of nothing": func(response http.ResponseWriter) {
			_, _ = io.Copy(response, struct{ io.Reader }{strings.NewReader("")})
		},
		"copy that fails at once": func(response http.ResponseWriter) {
			_, _ = io.Copy(response, struct{ io.Reader }{iotest.ErrReader(errors.New("unreadable"))})
		},
	} {
		t.Run(name, func(t *testing.T) {
			siteCaptureLog(t)
			status, body, err := getFrom(t, Chain(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				before(response)
				panic("boom")
			}), Recover()))
			if err != nil || status != http.StatusInternalServerError || !strings.Contains(body, "internal_error") {
				t.Errorf("status %d body %q error %v", status, body, err)
			}
		})
	}
}

func TestRecoverPassesAnAbortOnWithoutLoggingIt(t *testing.T) {
	logged := siteCaptureLog(t)
	var passedOn any
	handler := Recover()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	response := httptest.NewRecorder()
	func() {
		defer func() { passedOn = recover() }()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	if passedOn != http.ErrAbortHandler {
		t.Errorf("panic = %v, want http.ErrAbortHandler", passedOn)
	}
	if logged.String() != "" || response.Body.Len() != 0 {
		t.Errorf("log %q body %q, want neither", logged.String(), response.Body.String())
	}
}

func TestRecoverLogsThePanicValueAndTheStack(t *testing.T) {
	logged := siteCaptureLog(t)
	handler := Chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(errors.New("the shelf is missing"))
	}), RequestID(), Recover())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, want := range []string{
		"the shelf is missing", "stack=", "recover_response_test.go", "code=internal_error",
		"request_id=" + response.Header().Get("X-Request-ID"),
	} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log = %q, want %q in it", logged.String(), want)
		}
	}
}

func TestFlushAndTheResponseControllerWorkBehindRecover(t *testing.T) {
	release := make(chan struct{})
	var controllerErrors []error
	server := httptest.NewServer(Recover()(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		controller := http.NewResponseController(response)
		controllerErrors = []error{
			controller.SetReadDeadline(time.Now().Add(time.Hour)),
			controller.SetWriteDeadline(time.Now().Add(time.Hour)),
			controller.EnableFullDuplex(),
		}
		response.(http.Flusher).Flush()
		_, _ = io.WriteString(response, "first\n")
		response.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(response, "second\n")
	})))
	defer server.Close()
	response, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	// The handler is still waiting, so this line arrived because it was flushed.
	first, err := reader.ReadString('\n')
	close(release)
	if err != nil || first != "first\n" {
		t.Fatalf("first line %q, error %v", first, err)
	}
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != "second\n" {
		t.Fatalf("rest %q, error %v", rest, err)
	}
	for _, err := range controllerErrors {
		if err != nil {
			t.Errorf("ResponseController: %v", err)
		}
	}
}

func TestHijackWorksBehindRecover(t *testing.T) {
	for name, hijack := range map[string]func(http.ResponseWriter) error{
		"Hijacker": func(response http.ResponseWriter) error {
			connection, buffered, err := response.(http.Hijacker).Hijack()
			if err != nil {
				return err
			}
			defer connection.Close()
			_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
			return buffered.Flush()
		},
		"ResponseController": func(response http.ResponseWriter) error {
			connection, buffered, err := http.NewResponseController(response).Hijack()
			if err != nil {
				return err
			}
			defer connection.Close()
			_, _ = buffered.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
			return buffered.Flush()
		},
	} {
		t.Run(name, func(t *testing.T) {
			status, body, err := getFrom(t, Recover()(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				if err := hijack(response); err != nil {
					t.Error(err)
				}
			})))
			if err != nil || status != http.StatusOK || body != "ok" {
				t.Errorf("status %d body %q error %v", status, body, err)
			}
		})
	}
}

func TestRecoverOffersOnlyWhatTheWriterBehindItCan(t *testing.T) {
	for name, test := range map[string]struct {
		behind          http.ResponseWriter
		flushes, hijack bool
	}{
		"neither":       {behind: sitePlainWriter{httptest.NewRecorder()}},
		"flush":         {behind: httptest.NewRecorder(), flushes: true},
		"wrapped flush": {behind: siteUnwrappingWriter{sitePlainWriter{httptest.NewRecorder()}, httptest.NewRecorder()}, flushes: true},
		"hijack":        {behind: siteHijackingWriter{sitePlainWriter{httptest.NewRecorder()}}, hijack: true},
	} {
		t.Run(name, func(t *testing.T) {
			Recover()(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				_, flushes := response.(http.Flusher)
				_, hijacks := response.(http.Hijacker)
				if flushes != test.flushes || hijacks != test.hijack {
					t.Errorf("Flusher %v Hijacker %v, want %v %v", flushes, hijacks, test.flushes, test.hijack)
				}
				err := http.NewResponseController(response).Flush()
				if errors.Is(err, http.ErrNotSupported) == test.flushes {
					t.Errorf("Flush() = %v", err)
				}
			})).ServeHTTP(test.behind, httptest.NewRequest(http.MethodGet, "/", nil))
		})
	}
}

func TestACopyArrivesWholeBehindRecover(t *testing.T) {
	want := strings.Repeat("0123456789", 20_000)
	for _, length := range []int{0, 1, 511, 512, 513, len(want)} {
		status, body, err := getFrom(t, Recover()(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			copied, err := io.Copy(response, struct{ io.Reader }{strings.NewReader(want[:length])})
			if err != nil || copied != int64(length) {
				t.Errorf("Copy = %d, %v; want %d", copied, err, length)
			}
		})))
		if err != nil || status != http.StatusOK || body != want[:length] {
			t.Errorf("length %d: status %d, %d bytes, error %v", length, status, len(body), err)
		}
	}
}

func TestInformationalResponsesPassRecover(t *testing.T) {
	server := httptest.NewServer(Recover()(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusEarlyHints)
		response.WriteHeader(http.StatusTeapot)
	})))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer server.Close()
	var informational []int
	request, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), &httptrace.ClientTrace{
		Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
			informational = append(informational, code)
			return nil
		},
	}))
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusTeapot || len(informational) != 1 {
		t.Errorf("status %d, informational %v", response.StatusCode, informational)
	}
}

type sitePanickingReader struct{}

func (sitePanickingReader) Read([]byte) (int, error) { panic("boom in the reader") }

// sitePlainWriter is a response writer that can neither flush nor hijack.
type sitePlainWriter struct{ recorder *httptest.ResponseRecorder }

func (writer sitePlainWriter) Header() http.Header            { return writer.recorder.Header() }
func (writer sitePlainWriter) Write(data []byte) (int, error) { return writer.recorder.Write(data) }
func (writer sitePlainWriter) WriteHeader(status int)         { writer.recorder.WriteHeader(status) }

type siteUnwrappingWriter struct {
	sitePlainWriter
	behind http.ResponseWriter
}

func (writer siteUnwrappingWriter) Unwrap() http.ResponseWriter { return writer.behind }

type siteHijackingWriter struct{ sitePlainWriter }

func (siteHijackingWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, errors.New("not in this test")
}

// siteLog is a log that server goroutines write to while the test reads it.
type siteLog struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (log *siteLog) Write(data []byte) (int, error) {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.buffer.Write(data)
}

func (log *siteLog) String() string {
	log.mutex.Lock()
	defer log.mutex.Unlock()
	return log.buffer.String()
}

func siteCaptureLog(t *testing.T) *siteLog {
	t.Helper()
	captured := &siteLog{}
	previous := slog.Default()
	// SetDefault also redirects the log package; put it back as it was.
	output, flags := log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(captured, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(output)
		log.SetFlags(flags)
	})
	return captured
}
