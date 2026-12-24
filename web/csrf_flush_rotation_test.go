package web

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

func TestCSRFSecretIsGivenUpWhenTheSessionIsFlushed(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, inSession := range map[string]bool{"cookie": false, "session": true} {
			t.Run(name, func(t *testing.T) {
				sessDeleteRows(t, db)
				store := sessNewCounting(db)
				sessions := sessNew(t, sessConfig(), sessPersistent(t, store))
				csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf", UseSessions: inSession})
				if err != nil {
					t.Fatal(err)
				}
				server := httptest.NewServer(Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					session := SessionFromRequest(r)
					switch r.URL.Path {
					case "/form":
						_, _ = io.WriteString(w, CSRFToken(r))
					case "/name":
						session.Put("cart", "book")
					case "/sign-out":
						if err := auth.Logout(session); err != nil {
							t.Error(err)
						}
					case "/sign-out-and-ask":
						if err := auth.Logout(session); err != nil {
							t.Error(err)
						}
						_, _ = io.WriteString(w, CSRFToken(r))
					}
				}), sessions.Middleware, csrf.Middleware))
				defer server.Close()
				jar, err := cookiejar.New(nil)
				if err != nil {
					t.Fatal(err)
				}
				client := &http.Client{Jar: jar}
				get := func(path string) (*http.Response, string) {
					response, err := client.Get(server.URL + path)
					if err != nil {
						t.Fatal(err)
					}
					return response, sessBody(t, response)
				}
				post := func(path, token string) (*http.Response, string) {
					response, err := client.PostForm(server.URL+path, url.Values{"csrf_token": {token}})
					if err != nil {
						t.Fatal(err)
					}
					return response, sessBody(t, response)
				}
				secret := func(token string) string {
					value, ok := unmaskCSRF(token)
					if !ok {
						t.Fatalf("not a token: %q", token)
					}
					return string(value)
				}

				get("/name")
				_, before := get("/form")
				store.taken()
				// Asking again neither changes the session nor the secret.
				_, again := get("/form")
				if secret(again) != secret(before) {
					t.Error("the secret changed between two requests")
				}
				if calls := store.taken(); !slices.Equal(calls, []string{"find", "extend"}) {
					t.Errorf("calls of a request whose session holds a secret = %v", calls)
				}

				response, _ := post("/sign-out", before)
				if response.StatusCode != http.StatusOK {
					t.Fatalf("sign-out = %d", response.StatusCode)
				}
				var expired bool
				for _, cookie := range response.Cookies() {
					if cookie.Name == "s" {
						expired = cookie.MaxAge < 0
					}
				}
				if !expired || sessRowCount(t, db) != 0 {
					t.Errorf("after sign-out: expired cookie %v, rows %d", expired, sessRowCount(t, db))
				}
				if response, _ := post("/form", before); response.StatusCode != http.StatusForbidden {
					t.Errorf("a token from before the sign-out = %d, want 403", response.StatusCode)
				}

				// A token asked for after the flush belongs to the new secret.
				sessDeleteRows(t, db)
				client.Jar, err = cookiejar.New(nil)
				if err != nil {
					t.Fatal(err)
				}
				get("/name")
				_, before = get("/form")
				response, after := post("/sign-out-and-ask", before)
				if response.StatusCode != http.StatusOK || secret(after) == secret(before) {
					t.Fatalf("sign-out and ask = %d %q", response.StatusCode, after)
				}
				want := 0
				if inSession {
					want = 1 // an anonymous session, as for any visitor
				}
				if rows := sessRowCount(t, db); rows != want {
					t.Errorf("rows = %d, want %d", rows, want)
				}
				if response, _ := post("/form", after); response.StatusCode != http.StatusOK {
					t.Errorf("the new token = %d", response.StatusCode)
				}
				if response, _ := post("/form", before); response.StatusCode != http.StatusForbidden {
					t.Errorf("the old token = %d", response.StatusCode)
				}
			})
		}
	})
}

func TestCSRFFailuresAreLoggedWithTheirCause(t *testing.T) {
	logs := sessLogs(t)
	csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf", UseSessions: true})
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	RequestID()(csrf.Middleware(http.NotFoundHandler())).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	id := response.Header().Get("X-Request-ID")
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "session_unavailable") {
		t.Errorf("response = %d %q", response.Code, response.Body.String())
	}
	for _, part := range []string{"code=session_unavailable", "request_id=" + id, "session middleware"} {
		if !strings.Contains(logs.String(), part) {
			t.Errorf("log = %q, want %q", logs.String(), part)
		}
	}
}
