package web

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
)

// Recover answers a panic with 500 internal_error and logs the panic value and
// the stack. The headers that described the page that was not sent are removed;
// the request ID and the security headers stay.
//
// Once a response has started its status can no longer change, so a later panic
// ends in panic(http.ErrAbortHandler): the server cuts the response off and the
// client does not take what it received for the whole of it. A panic with
// http.ErrAbortHandler asks for exactly that and is passed on, not logged.
func Recover() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			tracked := &recoverWriter{ResponseWriter: response}
			defer func() {
				recovered := recover()
				if recovered == nil {
					return
				}
				if recovered == http.ErrAbortHandler {
					panic(recovered)
				}
				attributes := []any{
					"request_id", RequestIDFromContext(request.Context()),
					"panic", fmt.Sprint(recovered),
					"panic_type", fmt.Sprintf("%T", recovered),
					"stack", string(debug.Stack()),
				}
				if tracked.started {
					slog.ErrorContext(request.Context(), "recovered HTTP panic after the response started", attributes...)
					panic(http.ErrAbortHandler)
				}
				attributes = append(attributes, "code", "internal_error")
				slog.ErrorContext(request.Context(), "recovered HTTP panic", attributes...)
				removePageHeaders(response.Header())
				WriteError(response, request, http.StatusInternalServerError, "internal_error")
			}()
			next.ServeHTTP(tracked.withCapabilities(), request)
		})
	}
}

// pageHeaders describe the response a handler was preparing, together with
// every HX- header. They would be wrong on the error that is sent in its place.
var pageHeaders = []string{
	"Content-Length",
	"Content-Encoding",
	"Content-Disposition",
	"Content-Range",
	"ETag",
	"Last-Modified",
	"Cache-Control",
	"Expires",
	"Location",
}

func removePageHeaders(header http.Header) {
	// The map is walked because a handler can have set a name in a spelling
	// that Header.Del would not find.
	for name := range header {
		if strings.HasPrefix(strings.ToUpper(name), "HX-") ||
			slices.ContainsFunc(pageHeaders, func(other string) bool { return strings.EqualFold(name, other) }) {
			delete(header, name)
		}
	}
}

// recoverWriter records whether the response has started.
type recoverWriter struct {
	http.ResponseWriter
	started bool
}

func (writer *recoverWriter) WriteHeader(status int) {
	writer.ResponseWriter.WriteHeader(status)
	// An informational status other than 101 is followed by the response.
	if status >= http.StatusOK || status == http.StatusSwitchingProtocols {
		writer.started = true
	}
}

func (writer *recoverWriter) Write(data []byte) (int, error) {
	writer.started = true
	return writer.ResponseWriter.Write(data)
}

// ReadFrom keeps the writer behind able to send a file without copying it. The
// first bytes go through Write, so that a reader that fails before it has given
// anything leaves the response unstarted.
func (writer *recoverWriter) ReadFrom(source io.Reader) (int64, error) {
	var sent int64
	if !writer.started {
		const first = 512
		copied, err := io.CopyN(struct{ io.Writer }{writer}, source, first)
		if errors.Is(err, io.EOF) {
			return copied, nil
		}
		if err != nil {
			return copied, err
		}
		sent = copied
	}
	copied, err := io.Copy(writer.ResponseWriter, source)
	return sent + copied, err
}

func (writer *recoverWriter) FlushError() error {
	err := http.NewResponseController(writer.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		writer.started = true
	}
	return err
}

// Unwrap gives http.ResponseController what this type does not handle itself:
// deadlines and full duplex.
func (writer *recoverWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

type recoverFlusher struct{ writer *recoverWriter }

func (flusher recoverFlusher) Flush() { _ = flusher.writer.FlushError() }

type recoverHijacker struct{ writer *recoverWriter }

func (hijacker recoverHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	connection, buffered, err := http.NewResponseController(hijacker.writer.ResponseWriter).Hijack()
	if err == nil {
		hijacker.writer.started = true
	}
	return connection, buffered, err
}

// withCapabilities is the writer as a handler sees it: an http.Flusher and an
// http.Hijacker exactly when the writer behind it can flush and hijack.
func (writer *recoverWriter) withCapabilities() http.ResponseWriter {
	var flushes, hijacks bool
	for behind := writer.ResponseWriter; behind != nil; behind = unwrapped(behind) {
		switch behind.(type) {
		case http.Flusher, interface{ FlushError() error }:
			flushes = true
		}
		if _, ok := behind.(http.Hijacker); ok {
			hijacks = true
		}
	}
	switch {
	case flushes && hijacks:
		return struct {
			*recoverWriter
			recoverFlusher
			recoverHijacker
		}{writer, recoverFlusher{writer}, recoverHijacker{writer}}
	case flushes:
		return struct {
			*recoverWriter
			recoverFlusher
		}{writer, recoverFlusher{writer}}
	case hijacks:
		return struct {
			*recoverWriter
			recoverHijacker
		}{writer, recoverHijacker{writer}}
	default:
		return writer
	}
}

// unwrapped is the writer one layer down, or nil.
func unwrapped(response http.ResponseWriter) http.ResponseWriter {
	if wrapper, ok := response.(interface{ Unwrap() http.ResponseWriter }); ok {
		return wrapper.Unwrap()
	}
	return nil
}

// serverWriter is the innermost writer. http.MaxBytesReader asks only the
// writer it is given to close the connection after an oversized body, and only
// the server's own writer can.
func serverWriter(response http.ResponseWriter) http.ResponseWriter {
	for behind := unwrapped(response); behind != nil; behind = unwrapped(behind) {
		response = behind
	}
	return response
}
