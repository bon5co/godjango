package web

import (
	"bufio"
	"bytes"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxHeldResponse is how much of a response is held in memory while the session
// waits to be saved.
const maxHeldResponse = 1 << 20

// sessionWriter is the response writer a handler sees behind the session
// middleware. Once the session is changed it holds the response, unless it has
// started already, until the session is saved.
//
// It has no Unwrap: a caller could write around it.
type sessionWriter struct {
	out     http.ResponseWriter
	request *http.Request
	session *requestSession
	// entry is the header as it was when the request reached the middleware.
	entry http.Header

	// started is set once the response can no longer be held back: its status
	// was passed on, or the connection was taken over.
	started bool
	// status, header and body are the held response: the status, 0 while none
	// was chosen, the header as it was then, and what was written since.
	status int
	header http.Header
	length int64
	body   bytes.Buffer
	// failed is set when the session could not be saved and the response was
	// discarded.
	failed error
}

func (writer *sessionWriter) Header() http.Header {
	return writer.out.Header()
}

func (writer *sessionWriter) WriteHeader(status int) {
	if writer.failed != nil {
		return
	}
	if status < 100 || status > 999 {
		panic(fmt.Sprintf("invalid WriteHeader code %v", status))
	}
	informational := status < 200 && status != http.StatusSwitchingProtocols
	switch {
	case writer.started || informational:
		writer.out.WriteHeader(status)
	case writer.holds():
		writer.hold(status)
	default:
		writer.start()
		writer.out.WriteHeader(status)
	}
}

func (writer *sessionWriter) Write(data []byte) (int, error) {
	if writer.failed != nil {
		return 0, writer.failed
	}
	if !writer.started {
		if !writer.holds() {
			writer.start()
			return writer.out.Write(data)
		}
		writer.hold(http.StatusOK)
		// A held response refuses what net/http would refuse.
		if writer.status == http.StatusSwitchingProtocols ||
			writer.status == http.StatusNoContent || writer.status == http.StatusNotModified {
			return 0, http.ErrBodyNotAllowed
		}
		size := writer.body.Len() + len(data)
		if writer.length >= 0 && int64(size) > writer.length {
			return 0, http.ErrContentLength
		}
		if size <= maxHeldResponse {
			return writer.body.Write(data)
		}
		if err := writer.release(); err != nil {
			return 0, err
		}
	}
	return writer.out.Write(data)
}

// Flush implements http.Flusher.
func (writer *sessionWriter) Flush() {
	_ = writer.FlushError()
}

// FlushError saves a changed session and sends what there is of the response.
func (writer *sessionWriter) FlushError() error {
	if writer.failed != nil {
		return writer.failed
	}
	if !sessionReaches(writer.out, sessionCanFlush) {
		return http.ErrNotSupported
	}
	if !writer.started {
		if writer.holds() {
			writer.hold(http.StatusOK)
			if err := writer.release(); err != nil {
				return err
			}
		} else {
			writer.start()
		}
	}
	return http.NewResponseController(writer.out).Flush()
}

// Hijack saves a changed session and hands the connection over. A new token
// cannot reach the client that way, so a session that needs one is not stored.
func (writer *sessionWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if writer.failed != nil {
		return nil, nil, writer.failed
	}
	if !sessionReaches(writer.out, sessionCanHijack) {
		return nil, nil, http.ErrNotSupported
	}
	if _, err := writer.session.save(writer.request, false); err != nil {
		if !writer.started {
			writer.fail(err)
			return nil, nil, writer.failed
		}
		writer.logLateFailure(err)
		return nil, nil, err
	}
	if !writer.started && writer.status != 0 {
		writer.send(nil)
	}
	connection, buffered, err := http.NewResponseController(writer.out).Hijack()
	if err == nil {
		writer.started = true
	}
	return connection, buffered, err
}

func (writer *sessionWriter) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(writer.out).SetReadDeadline(deadline)
}

func (writer *sessionWriter) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(writer.out).SetWriteDeadline(deadline)
}

func (writer *sessionWriter) EnableFullDuplex() error {
	return http.NewResponseController(writer.out).EnableFullDuplex()
}

// holds reports whether a response that has not started is to be held.
func (writer *sessionWriter) holds() bool {
	return writer.status != 0 || writer.session.unsaved()
}

// hold keeps the status and the header for later. As in net/http the first
// status counts.
func (writer *sessionWriter) hold(status int) {
	if writer.status != 0 {
		return
	}
	writer.status = status
	writer.header = writer.out.Header().Clone()
	writer.length = -1
	if declared, err := strconv.ParseInt(writer.header.Get("Content-Length"), 10, 64); err == nil && declared >= 0 {
		writer.length = declared
	}
}

func (writer *sessionWriter) start() {
	writer.started = true
	varyOnCookie(writer.out.Header())
}

// release saves the session and then sends what was held. When the session
// cannot be saved the client gets that error and nothing else.
func (writer *sessionWriter) release() error {
	cookie, err := writer.session.save(writer.request, true)
	if err != nil {
		writer.fail(err)
		return writer.failed
	}
	writer.send(cookie)
	return nil
}

// send passes on the held response, with the session cookie.
func (writer *sessionWriter) send(cookie *sessionCookie) {
	writer.started = true
	header := writer.out.Header()
	if writer.status == 0 {
		writer.complete(header, cookie)
		return
	}
	// The header goes out as it was when the status was chosen. What was set
	// after that stays in the map, where trailers are read from.
	later := header.Clone()
	replaceSessionHeader(header, writer.header)
	writer.complete(header, cookie)
	writer.out.WriteHeader(writer.status)
	replaceSessionHeader(header, later)
	writer.complete(header, cookie)
	if writer.body.Len() > 0 {
		_, _ = writer.out.Write(writer.body.Bytes())
	}
	writer.body = bytes.Buffer{}
}

// complete adds to the header of the writer what the session needs there.
func (writer *sessionWriter) complete(header http.Header, cookie *sessionCookie) {
	varyOnCookie(header)
	if cookie != nil {
		writer.session.sessions.manager.WriteSessionCookie(writer.session.ctx, writer.out, cookie.token, cookie.expiry)
	}
}

// fail answers 500 session_unavailable in place of the handler's response: the
// header goes back to what it was on the way in, and nothing held is sent.
func (writer *sessionWriter) fail(err error) {
	writer.failed = fmt.Errorf("godjango web: the response was discarded, the session was not saved: %w", err)
	writer.started = true
	writer.body = bytes.Buffer{}
	header := writer.out.Header()
	replaceSessionHeader(header, writer.entry)
	varyOnCookie(header)
	serverError(writer.out, writer.request, "session_unavailable", err)
}

// finish is called when the handler has returned.
func (writer *sessionWriter) finish() {
	switch {
	case writer.failed != nil:
		writer.session.discard(writer.request)
		return
	case writer.started:
		// The response is on its way: only a session whose cookie the client
		// holds can still be saved.
		if _, err := writer.session.save(writer.request, false); err != nil {
			writer.logLateFailure(err)
			return
		}
	case writer.holds():
		if writer.release() != nil {
			// What Cycle or Flush gave up is still given up.
			writer.session.discard(writer.request)
			return
		}
	default:
		varyOnCookie(writer.out.Header())
	}
	writer.session.extend(writer.request)
}

func (writer *sessionWriter) logLateFailure(err error) {
	ctx := writer.request.Context()
	slog.ErrorContext(ctx, "session could not be saved after the response started",
		"request_id", RequestIDFromContext(ctx), "error", err)
}

func sessionCanFlush(response http.ResponseWriter) bool {
	switch response.(type) {
	case http.Flusher, interface{ FlushError() error }:
		return true
	}
	return false
}

func sessionCanHijack(response http.ResponseWriter) bool {
	_, ok := response.(http.Hijacker)
	return ok
}

// sessionReaches reports whether response, or a writer it wraps, has what has looks
// for. http.ResponseController looks the same way.
func sessionReaches(response http.ResponseWriter, has func(http.ResponseWriter) bool) bool {
	for {
		if has(response) {
			return true
		}
		wrapper, ok := response.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return false
		}
		response = wrapper.Unwrap()
	}
}

func varyOnCookie(header http.Header) {
	for _, value := range header.Values("Vary") {
		for _, name := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(name), "Cookie") {
				return
			}
		}
	}
	header.Add("Vary", "Cookie")
}

// replaceSessionHeader makes header, a map somebody else holds, equal to with.
func replaceSessionHeader(header, with http.Header) {
	clear(header)
	maps.Copy(header, with.Clone())
}
