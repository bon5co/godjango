package web

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/project"
	"github.com/go-chi/chi/v5"
)

// Site is the server a project describes: what the framework cannot know about
// it. Run assembles the rest, which is the database, the auth store and
// manager, sessions, CSRF protection, the router with the apps and the account
// pages, and the HTTP server.
type Site struct {
	// Project holds the settings and the apps. Its checks run before the
	// database is opened. Required.
	Project *project.Project
	// Database is the database to open. Its DSN is required.
	Database database.Config
	// AuthStoreOptions are what the auth store is built with.
	AuthStoreOptions []auth.StoreOption
	// Secret is SESSION_SECRET. The keys that protect sessions and password
	// reset links are derived from it. Required.
	Secret string
	// Port is PORT, 0 when it is not set. A port that is set is listened on on
	// every interface.
	Port     int
	Sessions SessionConfig
	CSRF     CSRFConfig
	// StatelessPaths are validated before anything starts. The chain that
	// Middleware returns is what exempts them.
	StatelessPaths StatelessPaths
	// Middleware returns the chain every request passes through, outermost
	// first. Required.
	Middleware func(SiteServices) []Middleware
	// RedirectHosts are the other hosts a "next" address may lead to after
	// sign-in.
	RedirectHosts []string
	// DisableSignup removes /accounts/signup/.
	DisableSignup bool
	// SendReset delivers a password reset link. Required.
	SendReset func(context.Context, ResetMessage) error
	// Routes registers the project's own routes, after those of the apps and the
	// account pages. Optional.
	Routes   func(chi.Router, RuntimeServices) error
	Timeouts Timeouts
}

// Timeouts are the limits of the HTTP server. A positive value replaces the
// default, a negative one switches the timeout off and zero keeps the default:
// 5s to read the headers, 30s to read a request, 30s to write a response, 2m for
// an idle connection and 10s to finish open requests at shutdown.
type Timeouts struct {
	ReadHeader, Read, Write, Idle, Shutdown time.Duration
}

// SiteServices are what a project builds its middleware chain from.
type SiteServices struct {
	Sessions      *Sessions
	CSRF          *CSRF
	Users         AuthBackend
	SessionSecret []byte
}

// Main runs the server a project describes and returns the exit status of the
// process: 0 after SIGINT or SIGTERM, 1 after an error, which it prints.
func Main(configure func() (Site, error)) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	site, err := configure()
	if err == nil {
		err = site.Run(ctx, os.Args[1:], os.Stdout)
	}
	// A signal that arrives while the server is still starting ends the start
	// with the error of the context. That is a stop, not a failure.
	if err != nil && !(ctx.Err() != nil && errors.Is(err, context.Canceled)) {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// Run checks the project, opens its database and serves until ctx ends.
// args are the arguments of the command: at most one, the address to listen on.
// Without one it is Port on every interface when Port is set, else
// 127.0.0.1:8000. The address that is listened on is written to output.
//
// GET /healthz answers 204 without passing any middleware.
func (site Site) Run(ctx context.Context, args []string, output io.Writer) error {
	// Each step runs only when the one before it succeeded, so that a
	// configuration that is refused creates no database file and opens no port.
	address, err := site.address(args)
	if err != nil {
		return err
	}
	csrf, err := site.validate()
	if err != nil {
		return err
	}
	if err := site.Project.Check(ctx); err != nil {
		return err
	}
	db, err := database.Open(ctx, site.Database)
	if err != nil {
		return err
	}
	defer db.Close()
	handler, err := site.handler(db, csrf)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	if output != nil {
		fmt.Fprintf(output, "Listening on http://%s/\n", listeningAddress(listener.Addr()))
	}
	return site.Timeouts.server(handler).Serve(ctx, listener)
}

// server is the HTTP server with the timeouts filled in.
func (timeouts Timeouts) server(handler http.Handler) Server {
	shutdown := chosenTimeout(timeouts.Shutdown, 10*time.Second)
	if shutdown < 0 {
		// Server reads zero and less as its default.
		shutdown = math.MaxInt64
	}
	// net/http reads a negative timeout as none.
	return Server{
		Handler:           handler,
		ShutdownTimeout:   shutdown,
		ReadHeaderTimeout: chosenTimeout(timeouts.ReadHeader, 5*time.Second),
		ReadTimeout:       chosenTimeout(timeouts.Read, 30*time.Second),
		WriteTimeout:      chosenTimeout(timeouts.Write, 30*time.Second),
		IdleTimeout:       chosenTimeout(timeouts.Idle, 2*time.Minute),
	}
}

func (site Site) address(args []string) (string, error) {
	switch {
	case len(args) > 1:
		return "", errors.New("godjango web: at most one argument is taken, the address to listen on")
	case site.Port < 0 || site.Port > 65535:
		return "", fmt.Errorf("godjango web: port %d is not between 1 and 65535", site.Port)
	case len(args) == 1 && args[0] == "":
		// net.Listen reads it as any port on every interface.
		return "", errors.New("godjango web: the address to listen on is empty")
	case len(args) == 1:
		return args[0], nil
	case site.Port != 0:
		return ":" + strconv.Itoa(site.Port), nil
	default:
		return "127.0.0.1:8000", nil
	}
}

// validate refuses what can be refused without the database, and returns the
// CSRF protection, which needs none.
func (site Site) validate() (*CSRF, error) {
	switch {
	case site.Project == nil:
		return nil, errors.New("godjango web: site project is required")
	case site.Database.DSN == "":
		return nil, errors.New("godjango web: site database address is required")
	case site.Secret == "":
		return nil, errors.New("godjango web: site secret is required")
	case site.Middleware == nil:
		return nil, errors.New("godjango web: site middleware is required")
	case site.SendReset == nil:
		return nil, errors.New("godjango web: password reset sender is required")
	}
	if err := site.StatelessPaths.Validate(); err != nil {
		return nil, err
	}
	// The session store needs the database. An empty one stands in, so that the
	// cookie settings are refused now.
	if _, err := NewSessions(site.Sessions, &SessionStore{}); err != nil {
		return nil, err
	}
	return NewCSRF(site.CSRF)
}

func (site Site) handler(db *database.DB, csrf *CSRF) (http.Handler, error) {
	store := auth.NewBunStore(db, site.AuthStoreOptions...)
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	sessionStore, err := NewSessionStore(store)
	if err != nil {
		return nil, err
	}
	sessions, err := NewSessions(site.Sessions, sessionStore)
	if err != nil {
		return nil, err
	}
	sessionSecret := siteKey(site.Secret, "session")
	services := RuntimeServices{
		Database:  db,
		Users:     manager,
		AuthStore: store,
		Login: func(request *http.Request, user *auth.User) error {
			return loginRequest(request, SessionFromRequest(request), user, sessionSecret, store.UpdateLastLogin)
		},
	}
	router, err := NewRouter(RouterConfig{
		Project:  site.Project,
		Services: services,
		Middleware: site.Middleware(SiteServices{
			Sessions:      sessions,
			CSRF:          csrf,
			Users:         manager,
			SessionSecret: sessionSecret,
		}),
	})
	if err != nil {
		return nil, err
	}
	accounts, err := NewAuthHandlers(AuthHandlerConfig{
		Backend:       manager,
		SessionSecret: sessionSecret,
		ResetTokens: auth.ResetTokenGenerator{
			Secret:  siteKey(site.Secret, "password-reset"),
			Timeout: 24 * time.Hour,
		},
		SendReset:     site.SendReset,
		AllowedHosts:  site.RedirectHosts,
		DisableSignup: site.DisableSignup,
	})
	if err != nil {
		return nil, err
	}
	accounts.Routes(router)
	if site.Routes != nil {
		if err := site.Routes(router, services); err != nil {
			return nil, err
		}
	}
	handler := http.NewServeMux()
	handler.HandleFunc("GET /healthz", func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusNoContent)
	})
	handler.Handle("/", router)
	return handler, nil
}

// siteKey derives the key for one purpose from the site's secret. Signed-in
// users stay signed in only while the derivation stays the same.
func siteKey(secret, purpose string) []byte {
	sum := sha256.Sum256([]byte(purpose + "\x00" + secret))
	return sum[:]
}

func chosenTimeout(set, standard time.Duration) time.Duration {
	if set != 0 {
		return set
	}
	return standard
}

// listeningAddress is the bound address as it is printed. A server that listens
// on every interface is bound to the unspecified address, [::] on most systems,
// and is written 0.0.0.0.
func listeningAddress(address net.Addr) string {
	if tcp, ok := address.(*net.TCPAddr); ok && tcp.IP.IsUnspecified() {
		return net.JoinHostPort("0.0.0.0", strconv.Itoa(tcp.Port))
	}
	return address.String()
}
