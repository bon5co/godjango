package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func TestSignupCanBeSwitchedOff(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		fixture := siteAccounts(t, siteBroken(), AuthHandlerConfig{DisableSignup: disabled})
		status, body := sitePage(t, fixture, "/accounts/login/?next=/x")
		if status != http.StatusOK {
			t.Fatalf("login page = %d", status)
		}
		if got := strings.Contains(body, "Sign up"); got == disabled {
			t.Errorf("DisableSignup=%v: login page links to sign-up: %v", disabled, got)
		}
		if got := strings.Contains(body, "/accounts/signup"); got == disabled {
			t.Errorf("DisableSignup=%v: login page names the sign-up address: %v", disabled, got)
		}
		want := http.StatusOK
		if disabled {
			want = http.StatusNotFound
		}
		if status, _ := sitePage(t, fixture, "/accounts/signup/"); status != want {
			t.Errorf("DisableSignup=%v: GET /accounts/signup/ = %d, want %d", disabled, status, want)
		}
		response := fixture.postForm(t, "/accounts/signup/", url.Values{
			"username": {"mallory"}, "email": {"mallory@example.com"},
			"password1": {"long-enough-1"}, "password2": {"long-enough-1"},
			"csrf_token": {fixture.csrfToken(t, "/")},
		})
		want = http.StatusSeeOther
		if disabled {
			want = http.StatusNotFound
		}
		siteExpectStatus(t, response, want)
		if created := len(fixture.backend.created); created != 0 && disabled {
			t.Errorf("a disabled sign-up created %d users", created)
		}
	}
}

func TestAccountAddressesWithoutTheSlashRedirect(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		fixture := siteAccounts(t, siteBroken(), AuthHandlerConfig{DisableSignup: disabled})
		for _, path := range []string{"/accounts/login", "/accounts/signup", "/accounts/password-change", "/accounts/password-reset"} {
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				for _, query := range []string{"", "?next=%2Fa%3Fb%3D1&x=%20"} {
					request, err := http.NewRequest(method, fixture.server.URL+path+query, nil)
					if err != nil {
						t.Fatal(err)
					}
					response, err := fixture.client.Do(request)
					if err != nil {
						t.Fatal(err)
					}
					response.Body.Close()
					if disabled && path == "/accounts/signup" {
						if response.StatusCode != http.StatusNotFound {
							t.Errorf("%s %s with sign-up off = %d, want 404", method, path, response.StatusCode)
						}
						continue
					}
					location := response.Header.Get("Location")
					if response.StatusCode != http.StatusMovedPermanently || location != path+"/"+query {
						t.Errorf("%s %s = %d to %q, want 301 to %q", method, path+query, response.StatusCode, location, path+"/"+query)
					}
				}
			}
		}
	}
}

// A middleware can route a path that reads like the address of another host.
func TestTheSlashRedirectStaysOnTheSite(t *testing.T) {
	handlers, err := NewAuthHandlers(AuthHandlerConfig{
		Backend: siteBroken(), SessionSecret: []byte("s"),
		ResetTokens: auth.ResetTokenGenerator{Secret: []byte("r"), Timeout: time.Hour},
		SendReset:   func(context.Context, ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(middleware.CleanPath)
	handlers.Routes(router)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.URL = &url.URL{Path: "//evil.example/../accounts/login"}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if got := response.Header().Get("Location"); response.Code != http.StatusMovedPermanently || got != "/accounts/login/" {
		t.Errorf("status %d Location %q, want /accounts/login/", response.Code, got)
	}
}

func TestSignInTrimsTheUsernameAndNeverThePassword(t *testing.T) {
	backend := siteBroken()
	backend.passwords["alice"] = " spaced secret "
	fixture := siteAccounts(t, backend, AuthHandlerConfig{})
	for _, test := range []struct {
		username, password string
		want               int
	}{
		{"alice", "spaced secret", http.StatusUnprocessableEntity},
		{"   ", " spaced secret ", http.StatusUnprocessableEntity},
		{" \talice \n", " spaced secret ", http.StatusSeeOther},
	} {
		token := fixture.csrfToken(t, "/")
		siteExpectStatus(t, fixture.postForm(t, "/accounts/login/", url.Values{
			"username": {test.username}, "password": {test.password}, "csrf_token": {token},
		}), test.want)
	}
}

func TestARefusedSignInShowsTheTrimmedUsername(t *testing.T) {
	fixture := siteAccounts(t, siteBroken(), AuthHandlerConfig{})
	response := fixture.postForm(t, "/accounts/login/", url.Values{
		"username": {"  carol  "}, "password": {"wrong"}, "csrf_token": {fixture.csrfToken(t, "/")},
	})
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || !strings.Contains(string(body), `value="carol"`) {
		t.Errorf("body = %q, %v", body, err)
	}
}

func TestSignupTakesAnEmailAddressOfAtMost254Characters(t *testing.T) {
	for length, want := range map[int]int{254: http.StatusSeeOther, 255: http.StatusUnprocessableEntity} {
		backend := siteBroken()
		fixture := siteAccounts(t, backend, AuthHandlerConfig{})
		// Characters are counted, not bytes: the local part is not ASCII.
		email := strings.Repeat("\u00e9", length-len("@example.com")) + "@example.com"
		response := fixture.postForm(t, "/accounts/signup/", url.Values{
			"username": {"mallory"}, "email": {"  " + email + "  "},
			"password1": {"long-enough-1"}, "password2": {"long-enough-1"},
			"csrf_token": {fixture.csrfToken(t, "/")},
		})
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != want {
			t.Fatalf("%d characters: status %d %q %v, want %d", length, response.StatusCode, body, err, want)
		}
		message := `id="email-error"><li>Ensure this value has at most 254 characters.</li>`
		if refused := strings.Contains(string(body), message); refused != (want != http.StatusSeeOther) {
			t.Errorf("%d characters: message shown at the field: %v: %q", length, refused, body)
		}
	}
}

// A boosted link or form, and a page restored from history, replace the whole
// body, so they are answered with more than the form.
func TestAccountPagesAnswerABoostedRequestWithTheWholePage(t *testing.T) {
	for _, test := range []struct {
		headers  []string
		fragment bool
	}{
		{headers: []string{"HX-Request"}, fragment: true},
		{headers: []string{"HX-Request", "HX-Boosted"}},
		{headers: []string{"HX-Request", "HX-History-Restore-Request"}},
	} {
		for path, heading := range map[string]string{
			"/accounts/login/":          "Sign in",
			"/accounts/signup/":         "Sign up",
			"/accounts/password-reset/": "Reset password",
		} {
			fixture := siteAccounts(t, siteBroken(), AuthHandlerConfig{})
			for _, name := range test.headers {
				fixture.headers.Set(name, "true")
			}
			_, body := sitePage(t, fixture, path)
			if fragment := strings.HasPrefix(body, "<form"); fragment != test.fragment {
				t.Errorf("%v %s: fragment = %v: %q", test.headers, path, fragment, body)
			}
			if !test.fragment && !strings.Contains(body, heading+"</h1>") {
				t.Errorf("%v %s: no heading %q: %q", test.headers, path, heading, body)
			}
		}
	}
}

func sitePage(t *testing.T, fixture *authHTTPFixture, path string) (int, string) {
	t.Helper()
	response := fixture.get(t, path)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(body)
}
