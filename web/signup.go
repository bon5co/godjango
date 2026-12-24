package web

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/web/view"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	signupUsernameMaxLength = 150
	signupInvalidUsername   = "Enter a valid username: letters, digits and @/./+/-/_ only."
	signupUsernameTaken     = "A user with that username already exists."
	signupPasswordMismatch  = "The two password fields did not match."
	signupPasswordMinLength = 8
	// 254 characters is what RFC 5321 allows an address, and the limit of the
	// invitation form.
	signupEmailMaxLength = 254
	signupEmailTooLong   = "Ensure this value has at most 254 characters."
)

// signupUsernamePattern is Django's UnicodeUsernameValidator: Python's \w is
// every Unicode letter or number plus the underscore.
var signupUsernamePattern = regexp.MustCompile(`^[\p{L}\p{N}_.@+-]+$`)

// ErrUsernameTaken is what an AuthBackend returns from CreateUser when the
// username is already in use. The default store reports the same condition as
// a database unique violation, which signup recognises on its own; a custom
// backend may return this error instead.
var ErrUsernameTaken = errors.New("godjango web: username is already taken")

func (handlers *AuthHandlers) signupForm(response http.ResponseWriter, request *http.Request) {
	if signupRedirectAuthenticated(response, request) {
		return
	}
	handlers.renderSignup(response, request, signupValues{next: request.URL.Query().Get("next")}, nil)
}

func (handlers *AuthHandlers) signup(response http.ResponseWriter, request *http.Request) {
	if signupRedirectAuthenticated(response, request) {
		return
	}
	if err := request.ParseForm(); err != nil {
		WriteError(response, request, http.StatusBadRequest, "invalid_form")
		return
	}
	form := NewForm(request.PostForm)
	values := signupValues{
		username: strings.TrimSpace(form.Value("username")),
		email:    strings.TrimSpace(form.Value("email")),
		next:     form.Value("next"),
	}
	normalized := auth.NormalizeUsername(values.username)
	form.Required("username", "email", "password1", "password2")
	if values.username != "" &&
		(utf8.RuneCountInString(normalized) > signupUsernameMaxLength ||
			!signupUsernamePattern.MatchString(normalized)) {
		form.AddError("username", signupInvalidUsername)
	}
	form.Email("email")
	if utf8.RuneCountInString(values.email) > signupEmailMaxLength {
		form.AddError("email", signupEmailTooLong)
	}
	form.MinLength("password1", signupPasswordMinLength)
	password := form.Value("password1")
	if password != "" && form.Value("password2") != "" && password != form.Value("password2") {
		form.AddError("password2", signupPasswordMismatch)
	}
	if !form.Valid() {
		handlers.renderSignup(response, request, values, form.Errors())
		return
	}
	// Without a session the new user could not be signed in, and the answer
	// would be 500 for an account that exists. So none is made.
	if SessionFromRequest(request) == nil {
		serverError(response, request, "session_unavailable", errNoSession)
		return
	}
	user, err := handlers.config.Backend.CreateUser(request.Context(), auth.CreateUserOptions{
		Username: values.username,
		Email:    values.email,
		Password: &password,
	})
	if err != nil {
		if signupIsUsernameTaken(err) {
			form.AddError("username", signupUsernameTaken)
			handlers.renderSignup(response, request, values, form.Errors())
			return
		}
		serverError(response, request, "auth_unavailable", err)
		return
	}
	if !handlers.signIn(response, request, user) {
		return
	}
	target := values.next
	if !IsSafeRedirect(request, target, handlers.config.AllowedHosts, RequestIsHTTPS(request)) {
		target = "/"
	}
	redirect(response, request, target)
}

type signupValues struct {
	username string
	email    string
	next     string
}

func (handlers *AuthHandlers) renderSignup(
	response http.ResponseWriter,
	request *http.Request,
	values signupValues,
	errors map[string][]string,
) {
	handlers.renderForm(response, request, "Sign up", view.FormData{
		Action:       "/accounts/signup/",
		Method:       http.MethodPost,
		CSRFToken:    CSRFToken(request),
		ErrorSummary: errors[""],
		Fields: []view.Field{
			{
				Name:         "username",
				Label:        "Username",
				Value:        values.username,
				Autocomplete: "username",
				Errors:       errors["username"],
			},
			{
				Name:         "email",
				Label:        "Email address",
				Type:         "email",
				Value:        values.email,
				Autocomplete: "email",
				Errors:       errors["email"],
			},
			{
				Name:         "password1",
				Label:        "Password",
				Type:         "password",
				Autocomplete: "new-password",
				Errors:       errors["password1"],
			},
			{
				Name:         "password2",
				Label:        "Confirm password",
				Type:         "password",
				Autocomplete: "new-password",
				Errors:       errors["password2"],
			},
			{Name: "next", Type: "hidden", Value: values.next},
		},
		SubmitLabel: "Sign up",
	}, errors, view.Link(signupAuthLink("/accounts/login/", values.next), "Sign in"))
}

// signupRedirectAuthenticated sends a signed-in visitor to "/" and reports
// whether it did.
func signupRedirectAuthenticated(response http.ResponseWriter, request *http.Request) bool {
	if _, ok := CurrentUser(request); !ok {
		return false
	}
	redirect(response, request, "/")
	return true
}

// signupAuthLink is the login or signup address, carrying next when present.
func signupAuthLink(path string, next string) string {
	if next == "" {
		return path
	}
	return path + "?next=" + url.QueryEscape(next)
}

// signupIsUsernameTaken recognises a duplicate username from the backend:
// the sentinel, a PostgreSQL unique violation on the username constraint, or a
// SQLite unique-constraint failure on auth_users.username.
func signupIsUsernameTaken(err error) bool {
	if errors.Is(err, ErrUsernameTaken) {
		return true
	}
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) {
		return pgError.Code == "23505" && strings.Contains(pgError.ConstraintName, "username")
	}
	var sqliteError interface{ Code() int }
	if errors.As(err, &sqliteError) {
		code := sqliteError.Code()
		return (code == 2067 || code == 1555) &&
			strings.Contains(err.Error(), "auth_users.username")
	}
	return false
}
