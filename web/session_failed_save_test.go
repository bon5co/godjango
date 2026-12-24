package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestSessionThatCannotBeSavedAnswersOnlyTheError(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, test := range map[string]struct {
			operation string
			act       func(r *http.Request)
			end       func(t *testing.T, w http.ResponseWriter)
		}{
			"create at return": {"create", nil, nil},
			"update at return": {"update", nil, nil},
			"delete at return": {"delete", func(r *http.Request) { _ = SessionFromRequest(r).Flush() }, nil},
			"at a flush": {"update", nil, func(t *testing.T, w http.ResponseWriter) {
				controller := http.NewResponseController(w)
				if err := controller.Flush(); err == nil {
					t.Error("FlushError of a failed save is nil")
				}
				if err := controller.Flush(); err == nil {
					t.Error("a later FlushError is nil")
				}
				if _, _, err := controller.Hijack(); err == nil {
					t.Error("Hijack after a failed save is nil")
				}
			}},
			"past 1 MiB": {"update", nil, func(t *testing.T, w http.ResponseWriter) {
				if n, err := w.Write(bytes.Repeat([]byte("x"), maxHeldResponse)); n != 0 || err == nil {
					t.Errorf("Write of a failed save = %d %v", n, err)
				}
			}},
		} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				logs := sessLogs(t)
				store := sessNewCounting(db)
				sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
				var cookie *http.Cookie
				if test.operation != "create" {
					cookie = sessStored(t, sessions)
				}
				store.fail[test.operation] = errors.New("database is down")
				csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf"})
				if err != nil {
					t.Fatal(err)
				}
				outer := func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("X-Outer", "kept")
						http.SetCookie(w, &http.Cookie{Name: "outer", Value: "kept"})
						next.ServeHTTP(w, r)
					})
				}
				handler := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Disposition", "attachment")
					w.Header().Set("Trailer", "X-Sum")
					if test.act != nil {
						test.act(r)
					} else {
						SessionFromRequest(r).Put("cart", "lamp")
					}
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, "order placed")
					if test.end != nil {
						test.end(t, w)
						w.WriteHeader(http.StatusCreated)
						if n, err := io.WriteString(w, "more"); n != 0 || err == nil {
							t.Errorf("Write after a failed save = %d %v", n, err)
						}
					}
				}), RequestID(), outer, sessions.Middleware, csrf.Middleware)
				request := httptest.NewRequest(http.MethodGet, "/", nil)
				if cookie != nil {
					request.AddCookie(cookie)
				}
				request.Header.Set("X-Request-ID", "request-42")
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)

				result := response.Result()
				want := "{\"code\":\"session_unavailable\",\"request_id\":\"request-42\"}\n"
				if result.StatusCode != http.StatusInternalServerError || response.Body.String() != want {
					t.Errorf("response = %d %q, want 500 %q", result.StatusCode, response.Body.String(), want)
				}
				var cookies []string
				for _, sent := range result.Cookies() {
					cookies = append(cookies, sent.Name)
				}
				if !slices.Equal(cookies, []string{"outer"}) {
					t.Errorf("cookies = %v, want only the one set outside the session middleware", cookies)
				}
				var names []string
				for header := range result.Header {
					names = append(names, header)
				}
				slices.Sort(names)
				if want := []string{"Content-Type", "Set-Cookie", "Vary", "X-Outer", "X-Request-Id"}; !slices.Equal(names, want) {
					t.Errorf("headers = %v, want %v", names, want)
				}
				if result.Header.Get("Vary") != "Cookie" || result.Header.Get("Content-Type") != "application/json; charset=utf-8" {
					t.Errorf("headers = %v", result.Header)
				}
				for _, part := range []string{"database is down", "request_id=request-42", "code=session_unavailable"} {
					if !strings.Contains(logs.String(), part) {
						t.Errorf("log = %q, want %q", logs.String(), part)
					}
				}
			})
		}
	})
}

func TestSessionWritesHaveADeadlineAndOutliveTheClient(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		store := sessNewCounting(db)
		var writes []string
		store.observe = func(operation string, ctx context.Context) {
			writes = append(writes, operation)
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 5*time.Second {
				t.Errorf("%s: deadline %v %v, want one within 5 seconds", operation, deadline, ok)
			}
			if ctx.Err() != nil {
				t.Errorf("%s: context is %v", operation, ctx.Err())
			}
		}
		sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
		serve := func(cookie *http.Cookie, act func(auth.Session)) *httptest.ResponseRecorder {
			ctx, leave := context.WithCancel(context.Background())
			defer leave()
			request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
			if cookie != nil {
				request.AddCookie(cookie)
			}
			response := httptest.NewRecorder()
			sessions.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				act(SessionFromRequest(r))
				leave() // the client goes away
			})).ServeHTTP(response, request)
			return response
		}
		created := serve(nil, func(s auth.Session) { s.Put("cart", "book") })
		cookie := sessCookies(created)[0]
		serve(cookie, func(s auth.Session) { s.Put("cart", "lamp") })
		serve(cookie, func(auth.Session) {})
		serve(cookie, func(s auth.Session) { _ = s.Flush() })
		if want := []string{"create", "update", "extend", "delete"}; !slices.Equal(writes, want) {
			t.Errorf("writes = %v, want %v", writes, want)
		}
		if rows := sessRowCount(t, db); rows != 0 {
			t.Errorf("rows = %d", rows)
		}
	})
}
