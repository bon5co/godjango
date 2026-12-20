// Package orgstest is the test kit for everything that sits on the
// organization pages. It starts a real HTTP server with the full middleware
// chain a generated --orgs project has (request ID, recovery, security headers,
// database-backed sessions, CSRF, authentication), the auth pages, and every
// organization route, on a fresh migrated database, and gives a test the
// handful of operations it needs:
//
//	env := orgstest.New(t)                       // SQLite; orgstest.Postgres() for PostgreSQL
//	alice := env.NewUser("alice")                // a user with a personal organization
//	browser := env.LoginAs(alice)                // a client holding alice's session cookie
//	page := browser.Get("/o/alice/")             // status, headers, parsed HTML
//	page.H1(); page.Links(); page.ByTestID("x")  // read the page
//	page = browser.PostForm("/orgs/new/", url.Values{"name": {"Acme"}}) // CSRF token added
//	page = browser.PostFormHTMX(...)             // the same with HX-Request: true
//	form, _ := page.Form("/orgs/new/")           // or submit the form exactly as the page
//	page = browser.Submit(form, url.Values{...}) // renders it, hidden CSRF field and all
//	acme := env.CreateOrganization(alice, "Acme", "acme")
//	env.AddMember(acme, bob, orgs.RoleAdmin)     // a second user with a role
//
// Clients do not follow redirects: a 303 is returned as it is, with Location.
// Requests carry no Origin header, which the CSRF middleware accepts, so
// PostForm exercises token validation; PostFormWithoutToken exercises the
// refusal. Users are created without a password (hashing costs a second per
// user); LoginAs signs a client in through a test-only route that runs the
// same auth.Login the login page runs. NewUserWithPassword and the real
// /accounts/login/ page are there when a test is about passwords.
//
// A test that needs another project app's routes passes WithApps; one that
// replaces the organization home passes WithHome. Invitation delivery is
// recorded: env.Invitations() returns every orgs.InvitationMessage sent.
//
// The kit imports orgs, so tests that use it are in an external test package
// (package orgs_test).
package orgstest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

type config struct {
	postgres        bool
	roles           orgs.RolePermissions
	apps            []project.App
	home            http.Handler
	now             func() time.Time
	invitationError error
}

// Option configures New.
type Option func(*config)

// Postgres runs the environment on a fresh PostgreSQL database created off
// GODJANGO_TEST_DATABASE_URL instead of a SQLite file.
func Postgres() Option { return func(c *config) { c.postgres = true } }

// WithRoles declares the project's application permissions per role.
func WithRoles(roles orgs.RolePermissions) Option { return func(c *config) { c.roles = roles } }

// WithApps adds project apps after auth and orgs, for apps that implement
// orgs.RouteProvider or web.RouteProvider.
func WithApps(apps ...project.App) Option {
	return func(c *config) { c.apps = append(c.apps, apps...) }
}

// WithHome replaces the organization home page.
func WithHome(home http.Handler) Option { return func(c *config) { c.home = home } }

// WithClock sets the clock the handlers use.
func WithClock(now func() time.Time) Option { return func(c *config) { c.now = now } }

// WithInvitationError makes the invitation sender fail with err, after
// recording the message.
func WithInvitationError(err error) Option { return func(c *config) { c.invitationError = err } }

type settings struct{ roles orgs.RolePermissions }

func (settings) Validate() error { return nil }

func (s settings) OrganizationRoles() orgs.RolePermissions { return s.roles }

// Env is one running environment.
type Env struct {
	T         testing.TB
	Server    *httptest.Server
	DB        *database.DB
	Store     *orgs.Store
	AuthStore *auth.BunStore
	Users     *auth.Manager
	Project   *project.Project
	Handlers  *orgs.Handlers

	secret []byte

	mutex       sync.Mutex
	invitations []orgs.InvitationMessage
}

// New builds an environment and registers its cleanup with t.
func New(t testing.TB, options ...Option) *Env {
	t.Helper()
	var cfg config
	for _, option := range options {
		option(&cfg)
	}
	apps := append([]project.App{auth.App, orgs.App}, cfg.apps...)
	var db *database.DB
	if cfg.postgres {
		db = testdb.Postgres(t, auth.App, orgs.App)
	} else {
		db = testdb.SQLite(t, auth.App, orgs.App)
	}
	store := auth.NewBunStore(db, auth.WithUserCreatedHook(orgs.PersonalOrganizationHook()))
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	configured, err := project.New(settings{roles: cfg.roles}, apps...)
	if err != nil {
		t.Fatal(err)
	}
	if err := configured.Check(context.Background()); err != nil {
		t.Fatal(err)
	}

	env := &Env{
		T: t, DB: db, AuthStore: store, Users: manager, Project: configured,
		Store:  orgs.NewStore(db),
		secret: derive("orgstest secret", "session"),
	}
	sessionStore, err := web.NewSessionStore(store)
	if err != nil {
		t.Fatal(err)
	}
	sessions, err := web.NewSessions(web.SessionConfig{
		CookieName:  "godjango_session",
		Lifetime:    time.Hour,
		IdleTimeout: 30 * time.Minute,
	}, sessionStore)
	if err != nil {
		t.Fatal(err)
	}
	csrf, err := web.NewCSRF(web.CSRFConfig{CookieName: "godjango_csrf"})
	if err != nil {
		t.Fatal(err)
	}
	services := web.RuntimeServices{
		Database:  db,
		Users:     manager,
		AuthStore: store,
		Login: func(request *http.Request, user *auth.User) error {
			return auth.Login(web.SessionFromRequest(request), user, env.secret)
		},
	}
	router, err := web.NewRouter(web.RouterConfig{
		Project:  configured,
		Services: services,
		Middleware: []web.Middleware{
			web.RequestID(),
			web.Recover(),
			web.SecurityHeaders(web.SecurityHeadersConfig{}),
			sessions.Middleware,
			csrf.Middleware,
			web.Authentication(manager, env.secret),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	authHandlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
		Backend:       manager,
		SessionSecret: env.secret,
		ResetTokens:   auth.ResetTokenGenerator{Secret: derive("orgstest secret", "reset"), Timeout: time.Hour},
		SendReset:     func(context.Context, web.ResetMessage) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	authHandlers.Routes(router)
	env.Handlers, err = orgs.NewHandlers(orgs.Config{
		Store: env.Store,
		Roles: cfg.roles,
		SendInvitation: func(_ context.Context, message orgs.InvitationMessage) error {
			env.mutex.Lock()
			env.invitations = append(env.invitations, message)
			env.mutex.Unlock()
			return cfg.invitationError
		},
		Home: cfg.home,
		Now:  cfg.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.Handlers.Routes(router, configured, services)
	router.Get("/__orgstest/login/{username}", env.loginRoute)
	router.Get("/__orgstest/csrf", func(response http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(response, web.CSRFToken(request))
	})

	env.Server = httptest.NewServer(router)
	t.Cleanup(env.Server.Close)
	return env
}

func derive(secret, purpose string) []byte {
	sum := sha256.Sum256([]byte(purpose + "\x00" + secret))
	return sum[:]
}

func (env *Env) loginRoute(response http.ResponseWriter, request *http.Request) {
	user, err := env.AuthStore.UserByUsername(request.Context(), chi.URLParam(request, "username"))
	if errors.Is(err, auth.ErrUserNotFound) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		http.Error(response, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := auth.Login(web.SessionFromRequest(request), user, env.secret); err != nil {
		http.Error(response, err.Error(), http.StatusInternalServerError)
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

// User is a user the kit created.
type User struct {
	*auth.User
	// Password is the raw password, empty for a user created without one.
	Password string
}

// NewUser creates a user through the manager on the hooked store, so the user
// has a personal organization, an email of username@example.com, and no usable
// password.
func (env *Env) NewUser(username string) *User {
	env.T.Helper()
	return env.newUser(username, nil)
}

// NewUserWithPassword creates a user whose password is hashed for real, for
// tests that log in through /accounts/login/.
func (env *Env) NewUserWithPassword(username, password string) *User {
	env.T.Helper()
	return env.newUser(username, &password)
}

// NewSuperuser creates a staff superuser with a personal organization. It
// exists to prove that is_superuser grants nothing inside an organization.
func (env *Env) NewSuperuser(username string) *User {
	env.T.Helper()
	created, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{
		Username:    username,
		Email:       username + "@example.com",
		IsStaff:     true,
		IsSuperuser: true,
	})
	if err != nil {
		env.T.Fatalf("orgstest: create superuser %q: %v", username, err)
	}
	return &User{User: created}
}

func (env *Env) newUser(username string, password *string) *User {
	env.T.Helper()
	created, err := env.Users.CreateUser(context.Background(), auth.CreateUserOptions{
		Username: username,
		Email:    username + "@example.com",
		Password: password,
	})
	if err != nil {
		env.T.Fatalf("orgstest: create user %q: %v", username, err)
	}
	user := &User{User: created}
	if password != nil {
		user.Password = *password
	}
	return user
}

// PersonalOrganization returns the user's personal organization.
func (env *Env) PersonalOrganization(user *User) orgs.Organization {
	env.T.Helper()
	found, err := env.Store.PersonalOrganization(context.Background(), user.ID)
	if err != nil {
		env.T.Fatalf("orgstest: personal organization of %q: %v", user.Username, err)
	}
	return *found
}

// CreateOrganization creates an organization owned by owner. An empty slug is
// derived from the name.
func (env *Env) CreateOrganization(owner *User, name, slug string) orgs.Organization {
	env.T.Helper()
	created, err := env.Store.CreateOrganization(context.Background(), orgs.NewOrganization{
		Name: name, Slug: slug, OwnerID: owner.ID,
	})
	if err != nil {
		env.T.Fatalf("orgstest: create organization %q: %v", name, err)
	}
	return *created
}

// AddMember makes user a member of the organization with the role.
func (env *Env) AddMember(organization orgs.Organization, user *User, role orgs.Role) {
	env.T.Helper()
	if err := env.Store.AddMembership(context.Background(), organization.ID, user.ID, role); err != nil {
		env.T.Fatalf("orgstest: add %q to %q: %v", user.Username, organization.Slug, err)
	}
}

// Invitations returns every invitation message the handlers have sent so far.
func (env *Env) Invitations() []orgs.InvitationMessage {
	env.mutex.Lock()
	defer env.mutex.Unlock()
	return append([]orgs.InvitationMessage(nil), env.invitations...)
}

// Client is an HTTP client with its own cookie jar.
type Client struct {
	env  *Env
	http *http.Client
	// User is the user the client was signed in as, nil for an anonymous one.
	User *User
}

// Anonymous returns a client with no session.
func (env *Env) Anonymous() *Client {
	env.T.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		env.T.Fatal(err)
	}
	return &Client{env: env, http: &http.Client{
		Jar:     jar,
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// LoginAs returns a client signed in as user.
func (env *Env) LoginAs(user *User) *Client {
	env.T.Helper()
	client := env.Anonymous()
	page := client.Get("/__orgstest/login/" + url.PathEscape(user.Username))
	if page.Status != http.StatusNoContent {
		env.T.Fatalf("orgstest: login as %q: status %d: %s", user.Username, page.Status, page.Body)
	}
	client.User = user
	return client
}

// Cookie returns the value of a cookie the client holds, or "".
func (client *Client) Cookie(name string) string {
	base, _ := url.Parse(client.env.Server.URL)
	for _, cookie := range client.http.Jar.Cookies(base) {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

// Get requests a path.
func (client *Client) Get(path string) *Page {
	client.env.T.Helper()
	return client.do(http.MethodGet, path, nil, nil)
}

// GetHTMX requests a path as HTMX does.
func (client *Client) GetHTMX(path string) *Page {
	client.env.T.Helper()
	return client.do(http.MethodGet, path, nil, http.Header{"HX-Request": {"true"}})
}

// CSRFToken returns a fresh token valid for this client's CSRF cookie.
func (client *Client) CSRFToken() string {
	client.env.T.Helper()
	return client.Get("/__orgstest/csrf").Body
}

// PostForm posts form values, adding the CSRF token unless the values carry
// one.
func (client *Client) PostForm(path string, values url.Values) *Page {
	client.env.T.Helper()
	return client.post(path, values, nil, true)
}

// PostFormHTMX is PostForm with the HX-Request header.
func (client *Client) PostFormHTMX(path string, values url.Values) *Page {
	client.env.T.Helper()
	return client.post(path, values, http.Header{"HX-Request": {"true"}}, true)
}

// PostFormWithoutToken posts exactly the values given, for tests of the CSRF
// refusal.
func (client *Client) PostFormWithoutToken(path string, values url.Values) *Page {
	client.env.T.Helper()
	return client.post(path, values, nil, false)
}

// Submit posts a form of a page the way a browser would: the form's own
// values, hidden CSRF field included, overridden by overrides.
func (client *Client) Submit(form Form, overrides url.Values) *Page {
	client.env.T.Helper()
	values := url.Values{}
	for name, current := range form.Values {
		values[name] = append([]string(nil), current...)
	}
	for name, current := range overrides {
		values[name] = append([]string(nil), current...)
	}
	return client.post(form.Action, values, nil, false)
}

func (client *Client) post(path string, values url.Values, header http.Header, addToken bool) *Page {
	client.env.T.Helper()
	posted := url.Values{}
	for name, current := range values {
		posted[name] = append([]string(nil), current...)
	}
	if addToken && posted.Get("csrf_token") == "" {
		posted.Set("csrf_token", client.CSRFToken())
	}
	headers := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
	for name, current := range header {
		headers[name] = current
	}
	return client.do(http.MethodPost, path, strings.NewReader(posted.Encode()), headers)
}

func (client *Client) do(method, path string, body io.Reader, header http.Header) *Page {
	client.env.T.Helper()
	request, err := http.NewRequest(method, client.env.Server.URL+path, body)
	if err != nil {
		client.env.T.Fatal(err)
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := client.http.Do(request)
	if err != nil {
		client.env.T.Fatalf("orgstest: %s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		client.env.T.Fatal(err)
	}
	return &Page{T: client.env.T, Path: path, Status: response.StatusCode, Header: response.Header, Body: string(content)}
}

// Page is a response, with the parsed document behind lazy accessors.
type Page struct {
	T      testing.TB
	Path   string
	Status int
	Header http.Header
	Body   string

	document *Node
}

// Document returns the parsed HTML.
func (page *Page) Document() *Node {
	if page.document == nil {
		page.document = parseHTML(page.Body)
	}
	return page.document
}

// Location returns the Location header of a redirect.
func (page *Page) Location() string { return page.Header.Get("Location") }

// Title returns the document title.
func (page *Page) Title() string { return page.Document().First("title").Text() }

// H1 returns the text of the first h1.
func (page *Page) H1() string { return page.Document().First("h1").Text() }

// Text returns all the visible text of the page.
func (page *Page) Text() string {
	if body := page.Document().First("body"); body != nil {
		return body.Text()
	}
	return page.Document().Text()
}

// ByTestID returns the element with the data-testid, or nil.
func (page *Page) ByTestID(id string) *Node {
	found := page.Document().Find(func(node *Node) bool { return node.Attrs["data-testid"] == id })
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

// Link is an anchor of a page.
type Link struct {
	Text string
	Href string
}

// Links returns every anchor with an href, in document order.
func (page *Page) Links() []Link {
	var links []Link
	for _, anchor := range page.Document().FindTag("a") {
		if href, ok := anchor.Attrs["href"]; ok {
			links = append(links, Link{Text: anchor.Text(), Href: href})
		}
	}
	return links
}

// LinkNamed returns the anchor with exactly this text.
func (page *Page) LinkNamed(text string) (Link, bool) {
	for _, link := range page.Links() {
		if link.Text == text {
			return link, true
		}
	}
	return Link{}, false
}

// Form is a form of a page with the values a browser would submit for it.
type Form struct {
	Action string
	Method string
	// Values holds every named input, hidden ones such as csrf_token included.
	Values url.Values
	// Fields lists the visible input names in order.
	Fields []string
	// Submit is the label of the form's submit button.
	Submit string
}

// Forms returns every form of the page.
func (page *Page) Forms() []Form {
	var forms []Form
	for _, element := range page.Document().FindTag("form") {
		form := Form{
			Action: element.Attr("action"),
			Method: strings.ToLower(element.Attr("method")),
			Values: url.Values{},
		}
		for _, input := range element.FindTag("input") {
			name := input.Attr("name")
			if name == "" {
				continue
			}
			form.Values.Set(name, input.Attr("value"))
			if input.Attr("type") != "hidden" {
				form.Fields = append(form.Fields, name)
			}
		}
		if button := element.First("button"); button != nil {
			form.Submit = button.Text()
		}
		forms = append(forms, form)
	}
	return forms
}

// Form returns the form that posts to action.
func (page *Page) Form(action string) (Form, bool) {
	for _, form := range page.Forms() {
		if form.Action == action {
			return form, true
		}
	}
	return Form{}, false
}

// ErrorCode returns the code of a JSON error body (web.WriteError), or "".
func (page *Page) ErrorCode() string {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal([]byte(page.Body), &body); err != nil {
		return ""
	}
	return body.Code
}

// FieldErrors returns the error messages shown under the named field.
func (page *Page) FieldErrors(name string) []string {
	list := page.Document().Find(func(node *Node) bool {
		return node.Tag == "ul" && node.Attr("id") == name+"-error"
	})
	var messages []string
	for _, item := range list {
		for _, entry := range item.FindTag("li") {
			messages = append(messages, entry.Text())
		}
	}
	return messages
}

// Contains reports whether the raw body contains text.
func (page *Page) Contains(text string) bool { return strings.Contains(page.Body, text) }
