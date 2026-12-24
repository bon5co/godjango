package management

// The files startproject writes. PROJECT_MODULE stands for the project's name;
// the other placeholders are filled by applyOrgsTemplate, differently for a
// project with and without organizations. They are the first code a user of the
// framework reads.

const generatedManageSource = `// Command manage runs this project's management commands: godjango migrate,
// createsuperuser and the rest, and those this project adds.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/bon5co/godjango/management"
	configuredproject "PROJECT_MODULE/internal/project"
)

func main() {
	configured, err := configuredproject.Configure()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(management.ExitFailure)
	}
	os.Exit(management.ExecuteProject(
		context.Background(),
		os.Args[1:],
		management.ProjectOptions{
			Project:  configured,
			Services: configuredproject.Services(),
			Commands: configuredproject.Commands(),
		},
		management.Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr},
	))
}
`

const generatedServerSource = `// Command server serves this project over HTTP. It takes at most one argument,
// the address to listen on. What it serves is described in internal/project.
package main

import (
	"os"

	"github.com/bon5co/godjango/web"
	configuredproject "PROJECT_MODULE/internal/project"
)

func main() {
	os.Exit(web.Main(configuredproject.Site))
}
`

const generatedSiteSource = `package project

import (
	"context"
	"errors"
ORGS_SITE_STD_IMPORT

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
ORGS_IMPORT
	gdproject "github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// Site is this project's server. cmd/server hands it to web.Main, which checks
// the project, opens the database and serves, so upgrading GoDjango upgrades
// that part. What is decided per project is decided here and in settings.go.
func Site() (web.Site, error) {
	settings, err := LoadRuntimeSettings()
	if err != nil {
		return web.Site{}, err
	}
	configured, err := Configure()
	if err != nil {
		return web.Site{}, err
	}
	return web.Site{
		Project:          configured,
		Database:         database.DefaultConfig(settings.DatabaseURL.Reveal()),
		AuthStoreOptions: AuthStoreOptions(),
		Secret:           settings.SessionSecret.Reveal(),
		Port:             settings.Port,
		Sessions:         SessionSettings(settings),
		CSRF:             CSRFSettings(settings),
		StatelessPaths:   StatelessPaths(),
		Middleware: func(services web.SiteServices) []web.Middleware {
			return Middleware(settings, services)
		},
		// Anybody can create an account at /accounts/signup/. Set this to true
		// to remove the page.
		DisableSignup: false,
		SendReset: func(context.Context, web.ResetMessage) error {
			return errors.New("password reset delivery is not configured")
		},
		Routes: func(router chi.Router, services web.RuntimeServices) error {
			return routes(router, configured, services)
		},
	}, nil
}

// AuthStoreOptions are what every auth store of this project is built with, in
// the server and in the management commands.
func AuthStoreOptions() []auth.StoreOption {
ORGS_AUTH_STORE_OPTIONS
}

ORGS_ROUTES
`

const generatedHomeRoutes = `// routes adds the pages of this project that belong to no app. It runs after
// those of the apps and the account pages are registered.
func routes(router chi.Router, configured *gdproject.Project, services web.RuntimeServices) error {
	// The home page, where signing in leads, unless an app answers GET / itself.
	if !router.Match(chi.NewRouteContext(), http.MethodGet, "/") {
		router.Get("/", home)
	}
	return nil
}
`

const generatedOrgsRoutes = `// routes adds the pages of this project that belong to no app. It runs after
// those of the apps and the account pages are registered.
func routes(router chi.Router, configured *gdproject.Project, services web.RuntimeServices) error {
	// Organizations: the root redirect, /orgs/, /o/{slug}/ and the invitation
	// pages. SendInvitation is where invitation delivery plugs in, as SendReset
	// is for password resets. Until then the accept link is only logged, so
	// invitations work locally without mail.
	orgHandlers, err := orgs.NewHandlers(orgs.Config{
		Store: orgs.NewStore(services.Database),
		Roles: OrganizationRoles(),
		SendInvitation: func(ctx context.Context, message orgs.InvitationMessage) error {
			slog.InfoContext(
				ctx,
				"invitation created",
				"organization", message.Organization.Slug,
				"email", message.Email,
				"url", message.URL,
			)
			return nil
		},
	})
	if err != nil {
		return err
	}
	orgHandlers.Routes(router, configured, services)
	return nil
}
`

const generatedHomeSource = `package project

import (
	"log/slog"
	"net/http"

	"github.com/bon5co/godjango/web"
	"github.com/bon5co/godjango/web/view"
)

// home is the page at "/". Make it your own, or give an app a route for GET /
// and this one is no longer registered.
func home(response http.ResponseWriter, request *http.Request) {
	const name = "PROJECT_MODULE"
	options := view.RenderOptions{
		Title: name,
		// The page says who is signed in, so no cache may keep it.
		CachePolicy: view.NoStore,
		Content: view.Page(name,
			view.Paragraph("You are not signed in."),
			view.Link("/accounts/login/", "Sign in"),
		),
	}
	if user, signedIn := web.CurrentUser(request); signedIn {
		options.CSRFToken = web.CSRFToken(request)
		options.Content = view.Page(name,
			view.Paragraph("Signed in as "+user.Username+"."),
			view.Form(view.FormData{
				Action:      "/accounts/logout/",
				CSRFToken:   options.CSRFToken,
				SubmitLabel: "Sign out",
			}),
		)
	}
	if err := view.Render(response, request, options); err != nil {
		slog.ErrorContext(request.Context(), "render the home page", "error", err)
	}
}
`

const generatedAppsSource = `package project

import (
	"github.com/bon5co/godjango/auth"
ORGS_IMPORT
	gdproject "github.com/bon5co/godjango/project"
)

// Apps are the apps of this project: the framework's first, then its own.
// godjango startapp adds to the list and leaves the rest of the file alone.
func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
ORGS_APP
	}
}
`

const generatedCommandsSource = `package project

import (
	"github.com/bon5co/godjango/management"
ORGS_IMPORT
)

// Commands are this project's management commands besides the built-in ones.
// godjango startapp adds those of a new app and leaves the rest of the file
// alone.
func Commands() []management.Command {
ORGS_COMMANDS_SERVICES
	var registered []management.Command
ORGS_COMMANDS
	return registered
}
`

// generatedSettingsSource is the project's settings file: the one place a
// reader looks to learn how this application is assembled. It is the
// analogue of Django's settings.py, and it is committed on purpose.
const generatedSettingsSource = `// Package project holds this project's settings.
//
// Everything here is source, not environment. How the application is
// assembled -- which middleware runs and in what order, which paths are
// served without a session, how long a session lives, how large a request
// body may be -- is the same in development, in staging and in production,
// so it belongs in a file that is reviewed, diffed and tested with the code
// it configures.
//
// Only the values that genuinely differ between one deployment and the next
// are read from the environment, and RuntimeSettings below is the complete
// list of them: the two secrets, the port, whether this is a debug build,
// and whether a proxy in front can be believed. If a new setting does not
// change between deployments, it goes above that struct as a literal rather
// than becoming another environment variable.
package project

import (
	"time"

	"github.com/bon5co/godjango/env"
	"github.com/bon5co/godjango/management"
ORGS_IMPORT
	gdproject "github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
)

// MaxRequestBody is the largest body the server will read, declared and
// streaming alike.
const MaxRequestBody = 1 << 20

// RequestBodyLimits is the body limit, by route family.
//
// One number is right for most applications, and MaxRequestBody is it. An
// application with an upload endpoint raises the ceiling on that prefix alone
// rather than raising it for the login form too:
//
//	ByPrefix: map[string]int64{"/api/uploads": 22 << 20},
//
// The longest matching prefix wins, and Reject lets an application serving
// somebody else's wire contract answer a refusal in that contract's shape.
func RequestBodyLimits() web.BodyLimits {
	return web.BodyLimits{Default: MaxRequestBody}
}

// StatelessPaths are the path prefixes served without session, CSRF or
// authentication state.
//
// A handler under one of these prefixes always sees an anonymous request:
// CurrentUser reports no user, CSRFToken is empty, and RequireAuthentication
// and RequirePermission refuse. They fail closed, so anything a stateless
// route authorizes has to travel in the request itself.
//
// Static files are here because they are served from disk and authorize
// nobody, so loading a session for each one is a database read that changes
// no byte of the response. Add API prefixes that serve programs rather than
// browsers. Adding a prefix removes authentication from those routes, which
// is exactly why this is a reviewed line of code and not a deployment
// setting.
func StatelessPaths() web.StatelessPaths {
	return web.StatelessPaths{"/static"}
}

// SessionSettings configure the session cookie and its lifetime.
func SessionSettings(runtime RuntimeSettings) web.SessionConfig {
	return web.SessionConfig{
		CookieName:  "godjango_session",
		Lifetime:    24 * time.Hour,
		IdleTimeout: 30 * time.Minute,
		Secure:      !runtime.Debug,
	}
}

// CSRFSettings configure the CSRF cookie.
//
// The secret behind the masked token lives in this cookie rather than in
// server-side session storage, which is Django's default too. Set UseSessions
// where this application shares a registrable domain with hosts it does not
// control and terminates its own TLS; it costs a stored session per visitor.
func CSRFSettings(runtime RuntimeSettings) web.CSRFConfig {
	return web.CSRFConfig{
		CookieName: "godjango_csrf",
		Secure:     !runtime.Debug,
	}
}

// HTTPServices are the long-lived pieces the middleware chain is built from.
type HTTPServices = web.SiteServices

// Middleware is the ordered chain every request passes through, outermost
// first. It is the analogue of Django's MIDDLEWARE, and the order is part of
// the security model rather than a preference:
//
//  1. trusted proxy resolves the client's real address and scheme, and has to
//     run before anything reads either
//  2. request ID preserves an edge ID or generates one
//  3. recovery converts a panic into a structured error
//  4. secure headers set CSP, frame, content-type and referrer policy
//  5. body limit refuses oversized bodies before anything parses them
//  6. sessions load and save the session token
//  7. CSRF validates unsafe methods against the session's origin
//  8. authentication loads and validates the session user
//
// The last three are wrapped in StatelessPaths().Exempt, so a request under a
// stateless prefix skips all three rather than being handed to middleware
// that has to special-case it.
func Middleware(runtime RuntimeSettings, services HTTPServices) []web.Middleware {
	stateless := StatelessPaths()
	return []web.Middleware{
		web.TrustedProxy(web.TrustedProxyConfig{TrustAnyPeer: runtime.TrustProxyHeaders}),
		web.RequestID(),
		web.Recover(),
		web.SecurityHeaders(web.SecurityHeadersConfig{HTTPS: !runtime.Debug}),
		RequestBodyLimits().Middleware(),
		stateless.Exempt(services.Sessions.Middleware),
		stateless.Exempt(services.CSRF.Middleware),
		stateless.Exempt(web.Authentication(services.Users, services.SessionSecret)),
	}
}

// Settings is the project-owned configuration contract the app registry
// validates at startup.
type Settings struct{}

func (Settings) Validate() error { return nil }

func Configure() (*gdproject.Project, error) {
	return gdproject.New(Settings{}, Apps()...)
}
ORGS_SETTINGS_FUNCS

// DatabaseSettings are what a database-only management command needs.
type DatabaseSettings struct {
	DatabaseURL env.Secret
}

// RuntimeSettings are the values that differ between deployments, and the
// complete list of them. Everything else about this application's assembly
// is a literal above.
type RuntimeSettings struct {
	DatabaseURL   env.Secret
	SessionSecret env.Secret
	Debug         bool
	// Port is PORT, 0 when it is not set. Setting it makes the server listen on
	// that port on every interface, which is what a platform that hands out a
	// port expects. Without it the server listens on 127.0.0.1:8000.
	// godjango runserver stays on 127.0.0.1 either way.
	Port int
	// TrustProxyHeaders believes X-Forwarded-For and X-Forwarded-Proto from
	// whatever address connected. Set it where a platform proxy terminates TLS
	// in front of a port only that proxy can reach (Dokploy, Railway, Fly); with
	// it unset behind such a proxy, every POST is rejected as a cross-origin
	// request because the server sees plain HTTP while the browser sends an
	// https Origin. Setting it on a port exposed directly to the internet is the
	// opposite mistake: any client can then name its own address and scheme.
	TrustProxyHeaders bool
}

func LoadDatabaseSettings() (DatabaseSettings, error) {
	directory, err := management.SettingsDirectory()
	if err != nil {
		return DatabaseSettings{}, err
	}
	var settings DatabaseSettings
	schema := env.New(
		env.Required("DATABASE_URL", &settings.DatabaseURL),
	)
	if err := schema.Load(env.WithWorkingDirectory(directory)); err != nil {
		return DatabaseSettings{}, err
	}
	return settings, nil
}

// LoadRuntimeSettings reads the environment and, for what it does not set, the
// .env file of the project. A compiled program that runs outside the source
// tree reads the .env file of its working directory, if there is one.
func LoadRuntimeSettings() (RuntimeSettings, error) {
	directory, err := management.SettingsDirectory()
	if err != nil {
		return RuntimeSettings{}, err
	}
	var settings RuntimeSettings
	schema := env.New(
		env.Required("DATABASE_URL", &settings.DatabaseURL),
		env.Required("SESSION_SECRET", &settings.SessionSecret),
		env.Optional("DEBUG", &settings.Debug, false),
		env.Optional("PORT", &settings.Port, 0),
		env.Optional("TRUST_PROXY_HEADERS", &settings.TrustProxyHeaders, false),
	)
	if err := schema.Load(env.WithWorkingDirectory(directory)); err != nil {
		return RuntimeSettings{}, err
	}
	return settings, nil
}
`

const generatedServicesSource = `package project

import (
	"context"
	"errors"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/migrations"
)

// Services are how the management commands reach this project. Each opens what
// it needs when a command asks for it, so a command that needs no database
// connects to none.
func Services() management.ProjectServices {
	return management.ProjectServices{
		Migrations: openMigrations,
		Auth:       openAuth,
		Users:      openUsers,
		Database: func(
			ctx context.Context,
		) (*database.DB, func() error, error) {
			db, err := openDatabase(ctx)
			if err != nil {
				return nil, nil, err
			}
			return db, db.Close, nil
		},
		RunServer: func(
			ctx context.Context,
			args []string,
			streams management.Streams,
		) error {
			settings, err := LoadRuntimeSettings()
			if err != nil {
				return err
			}
			return management.RunDevelopmentServer(ctx, settings.Port, args, streams)
		},
		DatabaseShell: func(
			ctx context.Context,
			args []string,
			streams management.Streams,
		) error {
			settings, err := LoadDatabaseSettings()
			if err != nil {
				return err
			}
			return management.RunDatabaseShell(ctx, settings.DatabaseURL.Reveal(), args, streams)
		},
	}
}

func openDatabase(ctx context.Context) (*database.DB, error) {
	settings, err := LoadDatabaseSettings()
	if err != nil {
		return nil, err
	}
	return database.Open(ctx, database.DefaultConfig(settings.DatabaseURL.Reveal()))
}

func openMigrations(
	ctx context.Context,
) (management.MigrationManager, func() error, error) {
	db, err := openDatabase(ctx)
	if err != nil {
		return nil, nil, err
	}
	configured, err := Configure()
	if err != nil {
		return nil, nil, errors.Join(err, db.Close())
	}
	catalog, err := migrations.CollectForDialect(configured, db.Dialect())
	if err != nil {
		return nil, nil, errors.Join(err, db.Close())
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		return nil, nil, errors.Join(err, db.Close())
	}
	return runner, db.Close, nil
}

// openAuth builds the project's user manager over its own connection pool; the
// caller closes the pool with the returned function. The server builds its auth
// store with the same AuthStoreOptions, so a user created by a management
// command or by an app command gets exactly what a user created by the server
// gets.
func openAuth(
	ctx context.Context,
) (*auth.Manager, func() error, error) {
	db, err := openDatabase(ctx)
	if err != nil {
		return nil, nil, err
	}
	manager := auth.NewManager(auth.NewBunStore(db, AuthStoreOptions()...), auth.NewPasswordHasher())
	return manager, db.Close, nil
}

func openUsers(
	ctx context.Context,
) (management.UserManager, func() error, error) {
	manager, cleanup, err := openAuth(ctx)
	if err != nil {
		return nil, nil, err
	}
	return manager, cleanup, nil
}
`
