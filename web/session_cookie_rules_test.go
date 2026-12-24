package web

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestSessionCookieIsSentForANewTokenAndForAnEndedSession(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for _, persistent := range []bool{true, false} {
			config := SessionConfig{
				CookieName: "s", Lifetime: 24 * time.Hour, IdleTimeout: 30 * time.Minute,
				Domain: "example.com", Path: "/shop", Secure: true,
				SameSite: http.SameSiteStrictMode, Persistent: persistent,
			}
			sessions := sessNew(t, config, sessPersistent(t, auth.NewBunStore(db)))
			before := time.Now()
			serve := func(cookie *http.Cookie, act func(auth.Session)) (*http.Cookie, int) {
				t.Helper()
				response := sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
					// A handler that names its own Vary keeps Cookie in it.
					w.Header().Set("Vary", "Accept")
					act(SessionFromRequest(r))
					_, _ = io.WriteString(w, "page")
				}, cookie)
				result := response.Result()
				if vary := strings.Join(result.Header.Values("Vary"), ","); !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Accept") {
					t.Errorf("Vary = %q", vary)
				}
				cookies := sessCookies(response)
				cacheControl := result.Header.Get("Cache-Control")
				if len(cookies) == 0 {
					if cacheControl != "" {
						t.Errorf("Cache-Control = %q without a cookie", cacheControl)
					}
					return nil, 0
				}
				sent := cookies[0]
				if cacheControl != `no-cache="Set-Cookie"` {
					t.Errorf("Cache-Control = %q", cacheControl)
				}
				if !sent.HttpOnly || !sent.Secure || sent.SameSite != http.SameSiteStrictMode ||
					sent.Domain != "example.com" || sent.Path != "/shop" {
					t.Errorf("cookie = %+v", sent)
				}
				return sent, len(cookies)
			}
			expectNew := func(step string, sent *http.Cookie, count int, previous *http.Cookie) *http.Cookie {
				t.Helper()
				if count != 1 || sent.Value == "" || sent.MaxAge < 0 {
					t.Fatalf("%s: %d cookies, %v", step, count, sent)
				}
				if previous != nil && previous.Value == sent.Value {
					t.Errorf("%s: the token did not change", step)
				}
				switch {
				case !persistent:
					if !sent.Expires.IsZero() || sent.MaxAge != 0 {
						t.Errorf("%s: cookie of the browser session expires %v", step, sent.Expires)
					}
				// The deadline, not the idle timeout.
				case sent.Expires.Before(before.Add(24*time.Hour-time.Minute)) || sent.Expires.After(time.Now().Add(24*time.Hour+time.Minute)):
					t.Errorf("%s: cookie expires %v, want in 24 hours", step, sent.Expires)
				}
				return sent
			}
			expectNone := func(step string, _ *http.Cookie, count int) {
				t.Helper()
				if count != 0 {
					t.Errorf("%s: %d cookies, want none", step, count)
				}
			}
			expectExpired := func(step string, sent *http.Cookie, count int) {
				t.Helper()
				if count != 1 || sent.Value != "" || sent.MaxAge >= 0 {
					t.Errorf("%s: %d cookies, %v, want the one that removes it", step, count, sent)
				}
			}

			sent, count := serve(nil, func(s auth.Session) { s.Put("cart", "book") })
			first := expectNew("first value", sent, count, nil)
			sent, count = serve(first, func(s auth.Session) { s.Put("cart", "lamp") })
			expectNone("another value", sent, count)
			sent, count = serve(first, func(s auth.Session) { s.Get("cart") })
			expectNone("read", sent, count)
			sent, count = serve(first, func(s auth.Session) {
				_ = s.Cycle()
				_ = s.Cycle()
			})
			second := expectNew("cycle", sent, count, first)
			sent, count = serve(second, func(s auth.Session) {
				_ = s.Flush()
				s.Put("cart", "map")
			})
			third := expectNew("flush and a value", sent, count, second)
			sent, count = serve(third, func(s auth.Session) { _ = s.Flush() })
			expectExpired("flush", sent, count)
			// The cookie of the client names no stored session now.
			sent, count = serve(third, func(s auth.Session) { _ = s.Flush() })
			expectNone("flush of an unknown token", sent, count)
			sent, count = serve(nil, func(s auth.Session) { _ = s.Flush() })
			expectNone("flush without a cookie", sent, count)
			sent, count = serve(third, func(s auth.Session) {
				_ = s.Flush()
				s.Put("cart", "pen")
			})
			expectNew("flush of an unknown token and a value", sent, count, third)
			sent, count = serve(nil, func(s auth.Session) {
				s.Put("cart", "pen")
				_ = s.Flush()
			})
			expectNone("a value that was flushed away", sent, count)
			sessDeleteRows(t, db)
		}
	})
}
