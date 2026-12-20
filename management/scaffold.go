package management

import (
	"context"
	"errors"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var scaffoldIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

type Scaffolder struct {
	FrameworkVersion string
	Database         string
	// FrameworkReplace is intended for framework development and tests. Normal
	// generated projects pin FrameworkVersion without a replace directive.
	FrameworkReplace string
	// Orgs generates a project with organizations: the marker records
	// orgs=true, the app registry lists orgs.App, and the generated server and
	// services wire the personal-organization hook, the organization routes and
	// the invitation sender.
	// RULING(Handler 2026-12-20): godjango startproject chooses whether a project has organizations.
	Orgs bool
}

func (scaffolder Scaffolder) StartProject(ctx context.Context, parent, name string) (root string, resultErr error) {
	if scaffolder.Database != "" && scaffolder.Database != "postgres" && scaffolder.Database != "sqlite" {
		return "", fmt.Errorf("godjango startproject: unsupported database %q", scaffolder.Database)
	}
	if !scaffoldIdentifier.MatchString(name) {
		return "", fmt.Errorf("godjango startproject: invalid project name %q", name)
	}
	if scaffolder.FrameworkVersion == "" ||
		scaffolder.FrameworkVersion == "(devel)" ||
		scaffolder.FrameworkVersion == "latest" {
		return "", errors.New("godjango startproject: a pinned framework version is required")
	}
	parent, err := filepath.Abs(parent)
	if err != nil {
		return "", err
	}
	root = filepath.Join(parent, name)
	if err := os.Mkdir(root, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("godjango startproject: refusing to overwrite %s", root)
		}
		return "", err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, os.RemoveAll(root))
		}
	}()

	for _, directory := range []string{
		"cmd/manage",
		"cmd/server",
		"internal/project",
		"apps",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(directory)), 0o755); err != nil {
			return "", err
		}
	}

	goMod := fmt.Sprintf(
		"module %s\n\ngo 1.26.5\n\nrequire github.com/bon5co/godjango %s\n",
		name,
		scaffolder.FrameworkVersion,
	)
	if scaffolder.FrameworkReplace != "" {
		replacement, err := filepath.Abs(scaffolder.FrameworkReplace)
		if err != nil {
			return "", err
		}
		goMod += "\nreplace github.com/bon5co/godjango => " + filepath.ToSlash(replacement) + "\n"
	}
	files := map[string]string{
		ProjectMarker: fmt.Sprintf(
			"module=%s\nframework=github.com/bon5co/godjango@%s\n",
			name,
			scaffolder.FrameworkVersion,
		) + orgsMarkerLine(scaffolder.Orgs),
		"go.mod": goMod,
		"cmd/manage/main.go": fmt.Sprintf(`package main

import (
	"context"
	"fmt"
	"os"

	"github.com/bon5co/godjango/management"
	configuredproject "%s/internal/project"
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
`, name),
		"cmd/server/main.go": `package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
ORGS_SERVER_STD_IMPORTS

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
ORGS_SERVER_IMPORT
	"github.com/bon5co/godjango/web"
	configuredproject "PROJECT_MODULE/internal/project"
)

func main() {
	address := "127.0.0.1:8000"
	if len(os.Args) > 1 {
		address = os.Args[1]
	}
	settings, err := configuredproject.LoadRuntimeSettings()
	if err != nil {
		exit(err)
	}
	db, err := database.Open(
		context.Background(),
		database.DefaultConfig(settings.DatabaseURL.Reveal()),
	)
	if err != nil {
		exit(err)
	}
	defer db.Close()
	configured, err := configuredproject.Configure()
	if err != nil {
		exit(err)
	}
ORGS_SERVER_CHECK
	store := auth.NewBunStore(db AUTH_STORE_OPTIONS)
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	sessionStore, err := web.NewSessionStore(store)
	if err != nil {
		exit(err)
	}
	sessions, err := web.NewSessions(configuredproject.SessionSettings(settings), sessionStore)
	if err != nil {
		exit(err)
	}
	csrf, err := web.NewCSRF(configuredproject.CSRFSettings(settings))
	if err != nil {
		exit(err)
	}
	if err := configuredproject.StatelessPaths().Validate(); err != nil {
		exit(err)
	}
	sessionSecret := derive(settings.SessionSecret.Reveal(), "session")
	resetSecret := derive(settings.SessionSecret.Reveal(), "password-reset")
	routerConfig := web.RouterConfig{
		Project: configured,
		Services: web.RuntimeServices{
			Database: db,
			Users: manager,
			AuthStore: store,
			Login: func(request *http.Request, user *auth.User) error {
				return auth.Login(web.SessionFromRequest(request), user, sessionSecret)
			},
		},
		// The chain and its order live in internal/project/settings.go.
		Middleware: configuredproject.Middleware(settings, configuredproject.HTTPServices{
			Sessions: sessions,
			CSRF: csrf,
			Users: manager,
			SessionSecret: sessionSecret,
		}),
	}
	router, err := web.NewRouter(routerConfig)
	if err != nil {
		exit(err)
	}
	authHandlers, err := web.NewAuthHandlers(web.AuthHandlerConfig{
		Backend: manager,
		SessionSecret: sessionSecret,
		ResetTokens: auth.ResetTokenGenerator{
			Secret: resetSecret,
			Timeout: 24 * time.Hour,
		},
		SendReset: func(context.Context, web.ResetMessage) error {
			return errors.New("password reset delivery is not configured")
		},
	})
	if err != nil {
		exit(err)
	}
	authHandlers.Routes(router)
ORGS_SERVER_ROUTES
	handler := http.NewServeMux()
	handler.HandleFunc("GET /healthz", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	handler.Handle("/", router)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		exit(err)
	}
	fmt.Fprintf(os.Stdout, "Starting development server at http://%s/\n", address)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := web.Server{
		Handler: handler,
		ShutdownTimeout: 10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout: 2 * time.Minute,
	}
	if err := server.Serve(ctx, listener); err != nil {
		exit(err)
	}
}

func derive(secret string, purpose string) []byte {
	sum := sha256.Sum256([]byte(purpose + "\x00" + secret))
	return sum[:]
}

func exit(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
`,
		"internal/project/settings.go": generatedSettingsSource,
		"internal/project/services.go": generatedServicesSource,
	}
	for fileName, content := range files {
		content = applyOrgsTemplate(content, scaffolder.Orgs)
		if scaffolder.Database == "sqlite" {
			content = strings.ReplaceAll(content, "database.DefaultConfig(", "database.DefaultSQLiteConfig(")
			content = strings.ReplaceAll(content, "management.RunDatabaseShell(ctx,", `management.RunDatabaseShellForDriver(ctx, "sqlite",`)
		}
		if scaffolder.Database == "sqlite" && fileName == "internal/project/settings.go" {
			content = strings.ReplaceAll(content,
				`env.Required("DATABASE_URL", &settings.DatabaseURL)`,
				`env.Optional("DATABASE_URL", &settings.DatabaseURL, env.Secret("sqlite:./db.sqlite"))`)
		}
		content = strings.ReplaceAll(content, "PROJECT_MODULE", name)
		if strings.HasSuffix(fileName, ".go") {
			formatted, err := format.Source([]byte(content))
			if err != nil {
				return "", fmt.Errorf("format generated %s: %w", fileName, err)
			}
			content = string(formatted)
		}
		if err := writeNew(filepath.Join(root, filepath.FromSlash(fileName)), content); err != nil {
			return "", err
		}
	}
	if err := writeAppRegistry(root, name, nil, scaffolder.Orgs); err != nil {
		return "", err
	}
	if err := runGoModTidy(ctx, root); err != nil {
		return "", err
	}
	return root, nil
}

func (scaffolder Scaffolder) StartApp(root, name string) error {
	if !scaffoldIdentifier.MatchString(name) {
		return fmt.Errorf("godjango startapp: invalid app name %q", name)
	}
	projectRoot, err := DiscoverProject(root)
	if err != nil {
		return err
	}
	module, err := moduleName(projectRoot)
	if err != nil {
		return err
	}
	appRoot := filepath.Join(projectRoot, "apps", name)
	if err := os.Mkdir(appRoot, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("godjango startapp: app %q already exists", name)
		}
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(appRoot)
		}
	}()

	for _, directory := range []string{"migrations", "templates"} {
		if err := os.Mkdir(filepath.Join(appRoot, directory), 0o755); err != nil {
			return err
		}
	}
	appSource := fmt.Sprintf(`package %s

import (
	"embed"
	"io/fs"
)

type App struct{}

func New() *App { return &App{} }

func (*App) Name() string { return %q }

//go:embed migrations
var migrationFiles embed.FS

func (*App) MigrationFS() fs.FS {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		panic(err)
	}
	return files
}
`, name, name)
	files := map[string]string{
		"app.go":    appSource,
		"models.go": "package " + name + "\n",
		"routes.go": `package ` + name + `

import "github.com/go-chi/chi/v5"

func (*App) Routes(router chi.Router) {
	RegisterRoutes(router)
}

func RegisterRoutes(chi.Router) {}
`,
		"commands.go": `package ` + name + `

import "github.com/bon5co/godjango/management"

// Commands returns this app's management commands. The project's services are
// passed in so a command can open the database the same way the built-in
// commands do, instead of re-reading settings and building its own pool.
func Commands(services management.ProjectServices) []management.Command {
	_ = services
	return nil
}
`,
		"migrations/README.md": "# Explicit paired SQL migrations for this app.\n",
	}
	for fileName, content := range files {
		if strings.HasSuffix(fileName, ".go") {
			formatted, formatErr := format.Source([]byte(content))
			if formatErr != nil {
				return formatErr
			}
			content = string(formatted)
		}
		if err := writeNew(filepath.Join(appRoot, filepath.FromSlash(fileName)), content); err != nil {
			return err
		}
	}

	apps, err := appDirectories(projectRoot)
	if err != nil {
		return err
	}
	// The generated cmd/manage passes a zero Scaffolder, so whether this
	// project has organizations is read from the marker startproject wrote.
	if err := writeAppRegistry(projectRoot, module, apps, projectUsesOrgs(projectRoot)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeAppRegistry(root, module string, apps []string, withOrgs bool) error {
	sort.Strings(apps)
	var imports strings.Builder
	var values strings.Builder
	var commands strings.Builder
	for _, app := range apps {
		_, _ = fmt.Fprintf(&imports, "\t%q\n", module+"/apps/"+app)
		_, _ = fmt.Fprintf(&values, "\t\t%s.New(),\n", app)
		_, _ = fmt.Fprintf(&commands, "\tregistered = append(registered, %s.Commands(services)...)\n", app)
	}
	// Order is part of the contract: auth first, then orgs, then the
	// project's own apps.
	frameworkImports := ""
	frameworkApps := "\t\tauth.App,\n"
	if withOrgs {
		frameworkImports = "\t\"github.com/bon5co/godjango/orgs\"\n"
		frameworkApps += "\t\torgs.App,\n"
	}
	source := fmt.Sprintf(`package project

import (
	"github.com/bon5co/godjango/auth"
%s	gdproject "github.com/bon5co/godjango/project"
%s)

func Apps() []gdproject.App {
	return []gdproject.App{
%s%s	}
}
`, frameworkImports, imports.String(), frameworkApps, values.String())
	formatted, err := format.Source([]byte(source))
	if err != nil {
		return err
	}
	path := filepath.Join(root, "internal", "project", "apps.go")
	if err := os.WriteFile(path, formatted, 0o644); err != nil {
		return err
	}

	// Only bind services when an app actually consumes them; an unused local
	// would not compile in a project with no apps yet.
	commandPreamble := ""
	if len(apps) > 0 {
		commandPreamble = "\tservices := Services()\n"
	}
	commandSource := fmt.Sprintf(`package project

import (
	"github.com/bon5co/godjango/management"
%s)

func Commands() []management.Command {
%s	var registered []management.Command
%s	return registered
}
`, imports.String(), commandPreamble, commands.String())
	formattedCommands, err := format.Source([]byte(commandSource))
	if err != nil {
		return err
	}
	return os.WriteFile(
		filepath.Join(root, "internal", "project", "commands.go"),
		formattedCommands,
		0o644,
	)
}

func appDirectories(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "apps"))
	if err != nil {
		return nil, err
	}
	var apps []string
	for _, entry := range entries {
		if entry.IsDir() && scaffoldIdentifier.MatchString(entry.Name()) {
			if _, err := os.Stat(filepath.Join(root, "apps", entry.Name(), "app.go")); err == nil {
				apps = append(apps, entry.Name())
			}
		}
	}
	sort.Strings(apps)
	return apps, nil
}

func moduleName(root string) (string, error) {
	content, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(content), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", errors.New("godjango: project go.mod has no module declaration")
}

func runGoModTidy(ctx context.Context, root string) error {
	command := exec.CommandContext(ctx, "go", "mod", "tidy")
	command.Dir = root
	command.Env = os.Environ()
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("godjango startproject: go mod tidy: %w\n%s", err, output)
	}
	return nil
}

func writeNew(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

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
ORGS_SETTINGS_IMPORT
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
type HTTPServices struct {
	Sessions      *web.Sessions
	CSRF          *web.CSRF
	Users         web.AuthBackend
	SessionSecret []byte
}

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
	Port          int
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
	root, err := management.DiscoverProject(".")
	if err != nil {
		return DatabaseSettings{}, err
	}
	var settings DatabaseSettings
	schema := env.New(
		env.Required("DATABASE_URL", &settings.DatabaseURL),
	)
	if err := schema.Load(env.WithWorkingDirectory(root)); err != nil {
		return DatabaseSettings{}, err
	}
	return settings, nil
}

func LoadRuntimeSettings() (RuntimeSettings, error) {
	root, err := management.DiscoverProject(".")
	if err != nil {
		return RuntimeSettings{}, err
	}
	var settings RuntimeSettings
	schema := env.New(
		env.Required("DATABASE_URL", &settings.DatabaseURL),
		env.Required("SESSION_SECRET", &settings.SessionSecret),
		env.Optional("DEBUG", &settings.Debug, false),
		env.Optional("PORT", &settings.Port, 8000),
		env.Optional("TRUST_PROXY_HEADERS", &settings.TrustProxyHeaders, false),
	)
	if err := schema.Load(env.WithWorkingDirectory(root)); err != nil {
		return RuntimeSettings{}, err
	}
	return settings, nil
}
`

const generatedServicesSource = `package project

import (
	"context"
	"errors"
	"fmt"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/management"
	"github.com/bon5co/godjango/migrations"
ORGS_SERVICES_IMPORT
)

func Services() management.ProjectServices {
	return management.ProjectServices{
		Migrations: openMigrations,
		Auth: openAuth,
		Users: openUsers,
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
			if len(args) == 0 {
				args = []string{fmt.Sprintf("127.0.0.1:%d", settings.Port)}
			}
			root, err := management.DiscoverProject(".")
			if err != nil {
				return err
			}
			return management.RunProjectProgram(ctx, root, "./cmd/server", args, streams)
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
// caller closes the pool with the returned function. Every place this project
// builds an auth store is here or in cmd/server, so a user created by a
// management command or by an app command gets exactly what a user created by
// the server gets.
func openAuth(
	ctx context.Context,
) (*auth.Manager, func() error, error) {
	db, err := openDatabase(ctx)
	if err != nil {
		return nil, nil, err
	}
	manager := auth.NewManager(auth.NewBunStore(db AUTH_STORE_OPTIONS), auth.NewPasswordHasher())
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
