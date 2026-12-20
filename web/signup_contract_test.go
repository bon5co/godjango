package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/jackc/pgx/v5/pgconn"
)

// CreateUser mirrors what auth.Manager does for the parts signup depends on:
// the username is NFKC normalised, a taken name is refused, and the password
// is stored.
func (backend *fakeAuthBackend) CreateUser(
	_ context.Context,
	options auth.CreateUserOptions,
) (*auth.User, error) {
	backend.created = append(backend.created, options)
	if backend.createErr != nil {
		return nil, backend.createErr
	}
	username := auth.NormalizeUsername(options.Username)
	if _, taken := backend.users[username]; taken {
		return nil, ErrUsernameTaken
	}
	user := &auth.User{
		ID:           fmt.Sprintf("user-%d", len(backend.users)+1),
		Username:     username,
		Email:        auth.NormalizeEmail(options.Email),
		PasswordHash: "encoded-" + *options.Password,
		IsStaff:      options.IsStaff,
		IsActive:     true,
		IsSuperuser:  options.IsSuperuser,
	}
	backend.users[username] = user
	backend.passwords[username] = *options.Password
	return user, nil
}

const (
	signupRequired = "This field is required."
	signupShort    = "Ensure this value has at least 8 characters."
	signupBadEmail = "Enter a valid email address."
)

func signupValuesFor(token string, overrides map[string]string) url.Values {
	values := url.Values{
		"username":   {"bob"},
		"email":      {"bob@example.com"},
		"password1":  {"long-enough-1"},
		"password2":  {"long-enough-1"},
		"csrf_token": {token},
	}
	for name, value := range overrides {
		values.Set(name, value)
	}
	return values
}

func signupBody(t *testing.T, response *http.Response) string {
	t.Helper()
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func signupHTMXPost(
	t *testing.T,
	fixture *authHTTPFixture,
	values url.Values,
) *http.Response {
	t.Helper()
	request, err := http.NewRequest(
		http.MethodPost,
		fixture.server.URL+"/accounts/signup/",
		strings.NewReader(values.Encode()),
	)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("HX-Request", "true")
	response, err := fixture.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestSignupFormRendersEverySpecifiedElement(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	response := fixture.get(t, "/accounts/signup/")
	body := signupBody(t, response)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%q", response.StatusCode, body)
	}
	if !strings.Contains(body, "<title>Sign up</title>") ||
		!strings.Contains(body, "<h1>Sign up</h1>") {
		t.Fatalf("title/h1 missing: %q", body)
	}
	if !strings.Contains(body, `action="/accounts/signup/"`) ||
		!strings.Contains(body, `name="csrf_token"`) {
		t.Fatalf("form action or CSRF token missing: %q", body)
	}
	if !strings.Contains(body, "<button type=\"submit\">Sign up</button>") {
		t.Fatalf("submit label missing: %q", body)
	}
	// Fields in order, with their labels and input types.
	order := []string{
		`<label for="username">Username</label>`,
		`<label for="email">Email address</label>`,
		`<label for="password1">Password</label>`,
		`<label for="password2">Confirm password</label>`,
		`name="next"`,
	}
	position := 0
	for _, fragment := range order {
		index := strings.Index(body[position:], fragment)
		if index < 0 {
			t.Fatalf("%q missing or out of order in %q", fragment, body)
		}
		position += index
	}
	for _, fragment := range []string{
		`name="email" type="email"`,
		`name="password1" type="password"`,
		`name="password2" type="password"`,
		`name="next" type="hidden"`,
	} {
		if !strings.Contains(body, fragment) {
			t.Fatalf("%q missing in %q", fragment, body)
		}
	}
}

func TestSignupCreatesActiveNonStaffUserLogsInAndRedirects(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, map[string]string{
		"email": " Bob@EXAMPLE.com ",
	}))
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", response.StatusCode)
	}
	if location := response.Header.Get("Location"); location != "/" {
		t.Fatalf("location = %q, want /", location)
	}
	if len(fixture.backend.created) != 1 {
		t.Fatalf("CreateUser calls = %d, want 1", len(fixture.backend.created))
	}
	options := fixture.backend.created[0]
	if options.Username != "bob" || options.Email != "Bob@EXAMPLE.com" ||
		options.Password == nil || *options.Password != "long-enough-1" ||
		options.IsStaff || options.IsSuperuser || options.IsActive != nil {
		t.Fatalf("CreateUser options = %+v", options)
	}
	if user := fixture.backend.users["bob"]; user == nil || !user.IsActive ||
		user.IsStaff || user.IsSuperuser {
		t.Fatalf("created user = %+v", user)
	}
	if cookie := namedCookie(t, response.Cookies(), "godjango_session"); cookie.Value == "" {
		t.Fatal("signup did not establish a session")
	}
	protected := fixture.get(t, "/protected")
	if got := signupBody(t, protected); protected.StatusCode != http.StatusOK || got != "bob" {
		t.Fatalf("protected status=%d body=%q, want signed in as bob", protected.StatusCode, got)
	}
}

// Login cycles an anonymous session, and an existing session of another user
// is flushed. Signup rides the same auth.Login, so a session id never survives
// the privilege change.
func TestSignupCyclesTheSessionLikeLogin(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	before := fixture.csrfToken(t, "/accounts/signup/")
	if optionalCookie(
		fixture.client.Jar.Cookies(mustURL(t, fixture.server.URL)),
		"godjango_session",
	) != nil {
		t.Fatal("rendering the signup form established a session")
	}
	response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(before, nil))
	response.Body.Close()
	first := namedCookie(t, response.Cookies(), "godjango_session").Value
	if first == "" {
		t.Fatal("no session after signup")
	}
	// A second signup in the same browser is refused (already signed in), so
	// the id above is the only one issued and it is the authenticated one.
	if got := fixture.sessionCookie(t).Value; got != first {
		t.Fatalf("session cookie = %q, want %q", got, first)
	}
}

func TestSignupNextRedirectFollowsLoginRules(t *testing.T) {
	for _, test := range []struct {
		name string
		next string
		want string
	}{
		{"safe relative path", "/invitations/abc/", "/invitations/abc/"},
		{"safe path with query", "/o/acme/?tab=1", "/o/acme/?tab=1"},
		{"absolute foreign host", "https://evil.example/steal", "/"},
		{"protocol relative", "//evil.example/steal", "/"},
		{"backslash", `/\evil.example`, "/"},
		{"javascript scheme", "javascript:alert(1)", "/"},
		{"empty", "", "/"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			token := fixture.csrfToken(t, "/accounts/signup/")
			response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, map[string]string{
				"next": test.next,
			}))
			response.Body.Close()
			if response.StatusCode != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", response.StatusCode)
			}
			if got := response.Header.Get("Location"); got != test.want {
				t.Fatalf("location = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSignupNextIsCarriedIntoTheFormFromTheQuery(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	response := fixture.get(t, "/accounts/signup/?next="+url.QueryEscape("/invitations/abc/?x=1&y=2"))
	body := signupBody(t, response)
	if !strings.Contains(body, `name="next" type="hidden" value="/invitations/abc/?x=1&amp;y=2"`) {
		t.Fatalf("hidden next missing in %q", body)
	}
}

func TestSignupWithHTMXUsesBrowserRedirectHeader(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := signupHTMXPost(t, fixture, signupValuesFor(token, map[string]string{
		"next": "/invitations/abc/",
	}))
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", response.StatusCode)
	}
	if got := response.Header.Get("HX-Redirect"); got != "/invitations/abc/" {
		t.Fatalf("HX-Redirect = %q", got)
	}
	if got := response.Header.Get("Location"); got != "" {
		t.Fatalf("Location = %q, want none", got)
	}
}

func TestSignupWithHTMXUnsafeNextFallsBackToRoot(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := signupHTMXPost(t, fixture, signupValuesFor(token, map[string]string{
		"next": "https://evil.example/",
	}))
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent ||
		response.Header.Get("HX-Redirect") != "/" {
		t.Fatalf("status=%d HX-Redirect=%q", response.StatusCode, response.Header.Get("HX-Redirect"))
	}
}

func TestSignupValidationMessagesAreExactAndKeepUsernameAndEmail(t *testing.T) {
	long150 := strings.Repeat("a", 150)
	long151 := strings.Repeat("a", 151)
	for _, test := range []struct {
		name      string
		overrides map[string]string
		field     string
		message   string
	}{
		{"empty username", map[string]string{"username": ""}, "username", signupRequired},
		{"blank username", map[string]string{"username": "   "}, "username", signupRequired},
		{"empty email", map[string]string{"email": ""}, "email", signupRequired},
		{"empty password1", map[string]string{"password1": "", "password2": ""}, "password1", signupRequired},
		{"empty password2", map[string]string{"password2": ""}, "password2", signupRequired},
		{"username too long", map[string]string{"username": long151}, "username", signupInvalidUsername},
		{"username with space", map[string]string{"username": "bob smith"}, "username", signupInvalidUsername},
		{"username with slash", map[string]string{"username": "bob/smith"}, "username", signupInvalidUsername},
		{"username with hash", map[string]string{"username": "bob#1"}, "username", signupInvalidUsername},
		{"username with exclamation", map[string]string{"username": "bob!"}, "username", signupInvalidUsername},
		{"username with emoji", map[string]string{"username": "bob😀"}, "username", signupInvalidUsername},
		{"username with markup", map[string]string{"username": "<b>"}, "username", signupInvalidUsername},
		{"username taken", map[string]string{"username": "alice"}, "username", signupUsernameTaken},
		{"username taken after NFKC", map[string]string{"username": "ａｌｉｃｅ"}, "username", signupUsernameTaken},
		{"invalid email", map[string]string{"email": "not-an-email"}, "email", signupBadEmail},
		{"email with display name", map[string]string{"email": "Bob <bob@example.com>"}, "email", signupBadEmail},
		{"password too short", map[string]string{"password1": "1234567", "password2": "1234567"}, "password1", signupShort},
		{"passwords differ", map[string]string{"password2": "something-else"}, "password2", signupPasswordMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			token := fixture.csrfToken(t, "/accounts/signup/")
			values := signupValuesFor(token, test.overrides)
			response := fixture.postForm(t, "/accounts/signup/", values)
			body := signupBody(t, response)
			if response.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%q", response.StatusCode, body)
			}
			errorList := regexp.MustCompile(
				`id="` + test.field + `-error"><li>([^<]*)</li></ul>`,
			).FindStringSubmatch(body)
			if errorList == nil || errorList[1] != test.message {
				t.Fatalf("%s error = %v, want exactly %q; body=%q", test.field, errorList, test.message, body)
			}
			// A taken username is only discovered by CreateUser's unique
			// violation; every other rejection happens before any insert.
			wantCreates := 0
			if test.message == signupUsernameTaken {
				wantCreates = 1
			}
			if len(fixture.backend.created) != wantCreates {
				t.Fatalf("CreateUser calls = %+v, want %d", fixture.backend.created, wantCreates)
			}
			// The entered username and email come back; no password does.
			username := strings.TrimSpace(values.Get("username"))
			if username != "" && !strings.Contains(body, `value="`+htmlEscaped(username)+`"`) {
				t.Fatalf("username %q not kept in %q", username, body)
			}
			if email := values.Get("email"); email != "" &&
				!strings.Contains(body, `value="`+htmlEscaped(email)+`"`) {
				t.Fatalf("email %q not kept in %q", email, body)
			}
			for _, password := range []string{values.Get("password1"), values.Get("password2")} {
				if password != "" && strings.Contains(body, password) {
					t.Fatalf("password %q echoed in %q", password, body)
				}
			}
			for _, name := range []string{"password1", "password2"} {
				if regexp.MustCompile(`name="` + name + `" type="password" value="[^"]`).MatchString(body) {
					t.Fatalf("%s has a value in %q", name, body)
				}
			}
		})
	}
	// The boundary itself is accepted.
	t.Run("username of exactly 150 characters is accepted", func(t *testing.T) {
		fixture := newAuthHTTPFixture(t)
		token := fixture.csrfToken(t, "/accounts/signup/")
		response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, map[string]string{
			"username": long150,
		}))
		response.Body.Close()
		if response.StatusCode != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", response.StatusCode)
		}
	})
}

func htmlEscaped(value string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;").Replace(value)
}

func TestSignupAcceptsEveryAllowedUsernameCharacter(t *testing.T) {
	for _, username := range []string{
		"a",
		"alice_smith",
		"alice.smith",
		"alice-smith",
		"alice+tag",
		"alice@example",
		"A.b-c_d+e@f9",
		"josé",
		"山田",
		"ユーザー",
		"имя",
		"٣٤٥",
		"ａｂｃ",
		"1",
	} {
		t.Run(username, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			token := fixture.csrfToken(t, "/accounts/signup/")
			response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, map[string]string{
				"username": username,
			}))
			body := signupBody(t, response)
			if response.StatusCode != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303; body=%q", response.StatusCode, body)
			}
			if fixture.backend.users[auth.NormalizeUsername(username)] == nil {
				t.Fatalf("user %q was not created", username)
			}
		})
	}
}

func TestSignupPasswordBoundaryOfEightCharacters(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, map[string]string{
		"password1": "12345678",
		"password2": "12345678",
	}))
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("8-character password: status = %d, want 303", response.StatusCode)
	}
}

func TestSignupAllFieldsEmptyReportsEveryRequiredError(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := fixture.postForm(t, "/accounts/signup/", url.Values{"csrf_token": {token}})
	body := signupBody(t, response)
	if response.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", response.StatusCode)
	}
	for _, field := range []string{"username", "email", "password1", "password2"} {
		if !strings.Contains(body, `id="`+field+`-error"><li>`+signupRequired+"</li>") {
			t.Fatalf("%s required error missing in %q", field, body)
		}
	}
}

func TestSignupValidationFailureOnHTMXReturnsFormFragment(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := signupHTMXPost(t, fixture, signupValuesFor(token, map[string]string{
		"email":    "nope",
		"username": "kept-name",
	}))
	body := signupBody(t, response)
	if response.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", response.StatusCode)
	}
	if strings.Contains(body, "<!doctype html>") || !strings.HasPrefix(body, "<form") ||
		!strings.Contains(body, signupBadEmail) || !strings.Contains(body, `value="kept-name"`) ||
		strings.Contains(body, "long-enough-1") {
		t.Fatalf("not a form fragment with kept values: %q", body)
	}
	if got := response.Header.Get("X-CSRF-Token"); got == "" {
		t.Fatal("422 response carries no fresh CSRF token header")
	}
}

func TestSignupMapsADuplicateReportedByTheBackendToTheUsernameMessage(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{"sentinel", ErrUsernameTaken},
		{"wrapped sentinel", fmt.Errorf("insert: %w", ErrUsernameTaken)},
		{"postgres unique violation", &pgconn.PgError{Code: "23505", ConstraintName: "auth_users_username_key"}},
		{"wrapped postgres unique violation", fmt.Errorf("hook: %w", &pgconn.PgError{Code: "23505", ConstraintName: "auth_users_username_key"})},
		{"sqlite unique violation", signupSQLiteError{code: 2067, text: "constraint failed: UNIQUE constraint failed: auth_users.username (2067)"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			fixture.backend.createErr = test.err
			token := fixture.csrfToken(t, "/accounts/signup/")
			response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, nil))
			body := signupBody(t, response)
			if response.StatusCode != http.StatusUnprocessableEntity ||
				!strings.Contains(body, `id="username-error"><li>`+signupUsernameTaken+"</li>") ||
				!strings.Contains(body, `value="bob"`) {
				t.Fatalf("status=%d body=%q", response.StatusCode, body)
			}
		})
	}
}

type signupSQLiteError struct {
	code int
	text string
}

func (err signupSQLiteError) Error() string { return err.text }
func (err signupSQLiteError) Code() int     { return err.code }

func TestSignupDoesNotMistakeOtherFailuresForADuplicateUsername(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{"generic error", errors.New("connection refused")},
		{"postgres unique violation on another constraint", &pgconn.PgError{Code: "23505", ConstraintName: "orgs_organizations_slug_key"}},
		{"postgres other violation", &pgconn.PgError{Code: "23503", ConstraintName: "auth_users_username_fkey"}},
		{"sqlite unique violation on another column", signupSQLiteError{code: 2067, text: "UNIQUE constraint failed: orgs_organizations.slug (2067)"}},
		{"sqlite other constraint", signupSQLiteError{code: 787, text: "FOREIGN KEY constraint failed auth_users.username"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			fixture.backend.createErr = test.err
			token := fixture.csrfToken(t, "/accounts/signup/")
			response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, nil))
			body := signupBody(t, response)
			if response.StatusCode != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500; body=%q", response.StatusCode, body)
			}
			if strings.Contains(body, signupUsernameTaken) {
				t.Fatalf("misreported as a duplicate username: %q", body)
			}
			protected := fixture.get(t, "/protected")
			protected.Body.Close()
			if protected.StatusCode != http.StatusUnauthorized {
				t.Fatalf("a failed signup logged someone in: %d", protected.StatusCode)
			}
		})
	}
}

func TestSignedInVisitorIsRedirectedFromSignup(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	fixture.login(t)

	response := fixture.get(t, "/accounts/signup/")
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther ||
		response.Header.Get("Location") != "/" {
		t.Fatalf("GET status=%d location=%q, want 303 /", response.StatusCode, response.Header.Get("Location"))
	}

	// The redirect holds whatever ?next= says; it is not an open redirect.
	response = fixture.get(t, "/accounts/signup/?next=https://evil.example/")
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/" {
		t.Fatalf("GET with next: status=%d location=%q", response.StatusCode, response.Header.Get("Location"))
	}

	// HTMX gets the browser-redirect header like every other redirect.
	request, err := http.NewRequest(http.MethodGet, fixture.server.URL+"/accounts/signup/", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("HX-Request", "true")
	htmx, err := fixture.client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	htmx.Body.Close()
	if htmx.StatusCode != http.StatusNoContent || htmx.Header.Get("HX-Redirect") != "/" {
		t.Fatalf("HTMX status=%d HX-Redirect=%q", htmx.StatusCode, htmx.Header.Get("HX-Redirect"))
	}
}

func TestSignedInVisitorCannotCreateAnotherUserThroughSignupPost(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	fixture.login(t)
	token := fixture.csrfToken(t, "/")
	response := fixture.postForm(t, "/accounts/signup/", signupValuesFor(token, nil))
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/" {
		t.Fatalf("status=%d location=%q", response.StatusCode, response.Header.Get("Location"))
	}
	if len(fixture.backend.created) != 0 {
		t.Fatalf("signup created a user for a signed-in visitor: %+v", fixture.backend.created)
	}
}

func TestSignupPostRequiresCSRF(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	fixture.csrfToken(t, "/accounts/signup/")
	for name, values := range map[string]url.Values{
		"missing token": signupValuesFor("", nil),
		"wrong token":   signupValuesFor("not-the-token", nil),
	} {
		values.Del("csrf_token")
		if name == "wrong token" {
			values.Set("csrf_token", "not-the-token")
		}
		response := fixture.postForm(t, "/accounts/signup/", values)
		response.Body.Close()
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403", name, response.StatusCode)
		}
	}
	if len(fixture.backend.created) != 0 {
		t.Fatalf("a CSRF-refused POST created a user: %+v", fixture.backend.created)
	}
}

func TestLoginPageLinksToSignupPreservingNext(t *testing.T) {
	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{"no next", "/accounts/login/", `href="/accounts/signup/"`},
		{
			"next is escaped",
			"/accounts/login/?next=" + url.QueryEscape("/invitations/a b/?x=1&y=2"),
			`href="/accounts/signup/?next=%2Finvitations%2Fa+b%2F%3Fx%3D1%26y%3D2"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			body := signupBody(t, fixture.get(t, test.path))
			if !strings.Contains(body, test.want) {
				t.Fatalf("%s missing in %q", test.want, body)
			}
		})
	}
}

func TestSignupPageLinksToLoginPreservingNext(t *testing.T) {
	for _, test := range []struct {
		name string
		path string
		want string
	}{
		{"no next", "/accounts/signup/", `href="/accounts/login/"`},
		{
			"next is escaped",
			"/accounts/signup/?next=" + url.QueryEscape("/invitations/abc/?x=1&y=2"),
			`href="/accounts/login/?next=%2Finvitations%2Fabc%2F%3Fx%3D1%26y%3D2"`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newAuthHTTPFixture(t)
			body := signupBody(t, fixture.get(t, test.path))
			if !strings.Contains(body, test.want) {
				t.Fatalf("%s missing in %q", test.want, body)
			}
		})
	}
}

// The login form is re-rendered on a failed sign-in; the signup link must
// follow the posted next, not be lost.
func TestLoginFailureKeepsTheSignupLinkWithNext(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	token := fixture.csrfToken(t, "/accounts/login/")
	response := fixture.postForm(t, "/accounts/login/", url.Values{
		"username":   {"alice"},
		"password":   {"wrong"},
		"next":       {"/invitations/abc/"},
		"csrf_token": {token},
	})
	body := signupBody(t, response)
	if response.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, `href="/accounts/signup/?next=%2Finvitations%2Fabc%2F"`) {
		t.Fatalf("status=%d body=%q", response.StatusCode, body)
	}
}
