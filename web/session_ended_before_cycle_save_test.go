package web

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/go-chi/chi/v5"
)

// sessPausedBackend stops once a new password is stored, until it is let go on.
type sessPausedBackend struct {
	*auth.Manager
	stored, proceed chan struct{}
}

func (backend sessPausedBackend) SetPassword(ctx context.Context, user *auth.User, password string) error {
	err := backend.Manager.SetPassword(ctx, user, password)
	backend.stored <- struct{}{}
	<-backend.proceed
	return err
}

// sessQuickUser stores an account whose password costs little to check, so that
// the test hashes at full strength only where the password is changed.
func sessQuickUser(t *testing.T, store *auth.BunStore, username, password string) {
	t.Helper()
	key, err := pbkdf2.Key(sha256.New, password, []byte("salt"), 1000, sha256.Size)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertUser(context.Background(), &auth.User{
		Username:     username,
		PasswordHash: "pbkdf2_sha256$1000$salt$" + base64.StdEncoding.EncodeToString(key),
		IsActive:     true,
		DateJoined:   time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// A page that polls sees the new password before the request that set it has
// saved its session, and ends the old one.
func TestPasswordChangeStaysSignedInWhenTheOldSessionWasEndedFirst(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for name, inSession := range map[string]bool{"CSRF cookie": false, "CSRF in the session": true} {
			t.Run(name, func(t *testing.T) {
				for _, table := range []string{"auth_users", "auth_sessions"} {
					if _, err := db.Bun().ExecContext(context.Background(), "DELETE FROM "+table); err != nil {
						t.Fatal(err)
					}
				}
				store := auth.NewBunStore(db)
				manager := auth.NewManager(store, auth.NewPasswordHasher())
				password := "alice-password"
				sessQuickUser(t, store, "alice", password)
				backend := sessPausedBackend{Manager: manager, stored: make(chan struct{}, 1), proceed: make(chan struct{})}
				secret := []byte("session-secret")
				handlers, err := NewAuthHandlers(AuthHandlerConfig{
					Backend:       backend,
					SessionSecret: secret,
					ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour},
					SendReset:     func(context.Context, ResetMessage) error { return nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf", UseSessions: inSession})
				if err != nil {
					t.Fatal(err)
				}
				router := chi.NewRouter()
				router.Use(sessNew(t, sessConfig(), sessPersistent(t, store)).Middleware, csrf.Middleware, Authentication(backend, secret))
				handlers.Routes(router)
				router.With(RequireAuthentication()).Get("/me", func(w http.ResponseWriter, r *http.Request) {
					user, _ := CurrentUser(r)
					_, _ = io.WriteString(w, user.Username)
				})
				server := httptest.NewServer(router)
				defer server.Close()
				// Runs before the server is closed, which waits for every handler.
				letGoOn := sync.OnceFunc(func() { close(backend.proceed) })
				defer letGoOn()
				jar, err := cookiejar.New(nil)
				if err != nil {
					t.Fatal(err)
				}
				client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				}}
				get := func(path string) (int, string, string) {
					response, err := client.Get(server.URL + path)
					if err != nil {
						t.Fatal(err)
					}
					return response.StatusCode, sessBody(t, response), response.Header.Get("X-CSRF-Token")
				}
				post := func(path string, values url.Values) (int, error) {
					response, err := client.PostForm(server.URL+path, values)
					if err != nil {
						return 0, err
					}
					response.Body.Close()
					return response.StatusCode, nil
				}

				_, _, token := get("/accounts/login/")
				if status, err := post("/accounts/login/", url.Values{
					"csrf_token": {token}, "username": {"alice"}, "password": {password},
				}); err != nil || status != http.StatusSeeOther {
					t.Fatalf("sign-in = %d %v", status, err)
				}
				_, _, token = get("/accounts/login/")
				changed := make(chan int, 1)
				go func() {
					// A request that fails has status 0.
					status, _ := post("/accounts/password-change/", url.Values{
						"csrf_token":    {token},
						"old_password":  {password},
						"new_password1": {"a-brand-new-password"},
						"new_password2": {"a-brand-new-password"},
					})
					changed <- status
				}()
				select {
				case <-backend.stored:
				case status := <-changed:
					t.Fatalf("the password change ended early with %d", status)
				}
				if status, _, _ := get("/me"); status != http.StatusUnauthorized {
					t.Errorf("the polling page = %d, want 401 for the old session", status)
				}
				if rows := sessRowCount(t, db); rows != 0 {
					t.Fatalf("rows after the polling page = %d, want the old session gone", rows)
				}
				letGoOn()
				if status := <-changed; status != http.StatusSeeOther {
					t.Fatalf("password change = %d", status)
				}
				if status, body, _ := get("/me"); status != http.StatusOK || body != "alice" {
					t.Errorf("after the password change /me = %d %q, want alice signed in", status, body)
				}
				if rows := sessRowCount(t, db); rows != 1 {
					t.Errorf("rows = %d, want 1", rows)
				}
			})
		}
	})
}

// sessMeanwhile serves a request whose handler waits while meanwhile runs, and
// only then acts on its session.
func sessMeanwhile(t *testing.T, handler func(act func(http.ResponseWriter, *http.Request)) http.Handler, cookie *http.Cookie, meanwhile func(), act func(http.ResponseWriter, *http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	entered, proceed := make(chan struct{}), make(chan struct{})
	served := make(chan *httptest.ResponseRecorder, 1)
	letGoOn := sync.OnceFunc(func() { close(proceed) })
	defer letGoOn()
	waiting := handler(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-proceed
		act(w, r)
	})
	go func() {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		waiting.ServeHTTP(response, request)
		served <- response
	}()
	<-entered
	meanwhile()
	letGoOn()
	return <-served
}

// sessValues are the values of the session the cookie names, among keys.
func sessValues(sessions *Sessions, cookie *http.Cookie, keys ...string) map[string]string {
	values := map[string]string{}
	for _, key := range keys {
		if value, found := sessValue(sessions, cookie, key); found {
			values[key] = value
		}
	}
	return values
}

var sessUser = &auth.User{ID: "user-1", PasswordHash: "encoded"}

func TestSignInOnAnAnonymousSessionDeletedMeanwhileStartsItsOwn(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for _, backend := range sessBackends(t, db) {
			t.Run(backend.name, func(t *testing.T) {
				backend.wipe()
				sessions := sessNew(t, sessConfig(), backend.store)
				anonymous := sessStored(t, sessions) // holds cart
				response := sessMeanwhile(t, func(act func(http.ResponseWriter, *http.Request)) http.Handler {
					return sessions.Middleware(http.HandlerFunc(act))
				}, anonymous, backend.wipe, func(_ http.ResponseWriter, r *http.Request) {
					if err := auth.Login(SessionFromRequest(r), sessUser, []byte("secret")); err != nil {
						t.Error(err)
					}
				})
				cookies := sessCookies(response)
				if len(cookies) != 1 || cookies[0].Value == "" || cookies[0].Value == anonymous.Value {
					t.Fatalf("cookies = %v, want one with a new token", cookies)
				}
				if rows := backend.rows(); rows != 1 {
					t.Errorf("sessions stored = %d, want 1", rows)
				}
				values := sessValues(sessions, cookies[0], auth.SessionUserIDKey, auth.SessionAuthHashKey, "cart")
				want := map[string]string{
					auth.SessionUserIDKey:   sessUser.ID,
					auth.SessionAuthHashKey: sessUser.SessionAuthHash([]byte("secret")),
				}
				if !maps.Equal(values, want) {
					t.Errorf("session = %v, want the sign-in alone", values)
				}
			})
		}
	})
}

func TestCycleOntoASignedOutSessionKeepsOnlyWhatWasPutSince(t *testing.T) {
	cycle := func(s auth.Session) {
		if err := s.Cycle(); err != nil {
			panic(err)
		}
	}
	steps := map[string]struct {
		act func(auth.Session)
		// want is what the session of the request's own holds; nil for none.
		want map[string]string
	}{
		"another key": {
			act:  func(s auth.Session) { cycle(s); s.Put("theme", "dark") },
			want: map[string]string{"theme": "dark"},
		},
		"the value that was there": {
			act:  func(s auth.Session) { cycle(s); s.Put("cart", "book") },
			want: map[string]string{"cart": "book"},
		},
		"nothing":                  {act: cycle},
		"a put before the cycle":   {act: func(s auth.Session) { s.Put("theme", "dark"); cycle(s) }},
		"a put between two cycles": {act: func(s auth.Session) { cycle(s); s.Put("theme", "dark"); cycle(s) }},
		"a put taken back":         {act: func(s auth.Session) { cycle(s); s.Put("theme", "dark"); s.Delete("theme") }},
	}
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for _, mode := range []string{"no CSRF", "CSRF in the session"} {
			for name, step := range steps {
				for _, backend := range sessBackends(t, db) {
					t.Run(mode+"/"+name+"/"+backend.name, func(t *testing.T) {
						backend.wipe()
						sessions := sessNew(t, sessConfig(), backend.store)
						csrf, err := NewCSRF(CSRFConfig{CookieName: "csrf", UseSessions: true})
						if err != nil {
							t.Fatal(err)
						}
						chain := func(act func(http.ResponseWriter, *http.Request)) http.Handler {
							if mode == "no CSRF" {
								return sessions.Middleware(http.HandlerFunc(act))
							}
							return sessions.Middleware(csrf.Middleware(http.HandlerFunc(act)))
						}
						serve := func(cookie *http.Cookie, act func(auth.Session)) *httptest.ResponseRecorder {
							request := httptest.NewRequest(http.MethodGet, "/", nil)
							if cookie != nil {
								request.AddCookie(cookie)
							}
							response := httptest.NewRecorder()
							chain(func(_ http.ResponseWriter, r *http.Request) { act(SessionFromRequest(r)) }).ServeHTTP(response, request)
							return response
						}
						signedIn := sessCookies(serve(nil, func(s auth.Session) {
							s.Put("cart", "book")
							if err := auth.Login(s, sessUser, []byte("secret")); err != nil {
								t.Error(err)
							}
						}))[0]

						response := sessMeanwhile(t, chain, signedIn, func() {
							serve(signedIn, func(s auth.Session) {
								if err := auth.Logout(s); err != nil {
									t.Error(err)
								}
							})
						}, func(w http.ResponseWriter, r *http.Request) {
							step.act(SessionFromRequest(r))
							_, _ = io.WriteString(w, "page")
						})
						if response.Code != http.StatusOK || response.Body.String() != "page" {
							t.Errorf("response = %d %q", response.Code, response.Body.String())
						}
						cookies := sessCookies(response)
						if step.want == nil {
							if len(cookies) != 0 || backend.rows() != 0 {
								t.Errorf("cookies %v, sessions stored %d, want neither", cookies, backend.rows())
							}
							return
						}
						if len(cookies) != 1 || cookies[0].Value == signedIn.Value || backend.rows() != 1 {
							t.Fatalf("cookies %v, sessions stored %d, want one new of each", cookies, backend.rows())
						}
						values := sessValues(sessions, cookies[0], auth.SessionUserIDKey, auth.SessionAuthHashKey, "cart", "theme")
						if !maps.Equal(values, step.want) {
							t.Errorf("session = %v, want %v", values, step.want)
						}
					})
				}
			}
		}
	})
}

// A token that can no longer reach the client is not stored, whatever was put.
func TestCycleOntoASignedOutSessionAfterTheResponseStarted(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		for _, backend := range sessBackends(t, db) {
			t.Run(backend.name, func(t *testing.T) {
				backend.wipe()
				logs := sessLogs(t)
				sessions := sessNew(t, sessConfig(), backend.store)
				cookie := sessStored(t, sessions)
				response := sessMeanwhile(t, func(act func(http.ResponseWriter, *http.Request)) http.Handler {
					return sessions.Middleware(http.HandlerFunc(act))
				}, cookie, backend.wipe, func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "page")
					_ = SessionFromRequest(r).Cycle()
					SessionFromRequest(r).Put("theme", "dark")
				})
				if len(sessCookies(response)) != 0 || backend.rows() != 0 {
					t.Errorf("cookies %v, sessions stored %d", sessCookies(response), backend.rows())
				}
				if !strings.Contains(logs.String(), "level=WARN") || slices.Contains(strings.Fields(logs.String()), "level=ERROR") {
					t.Errorf("log = %q, want the warning", logs.String())
				}
			})
		}
	})
}
