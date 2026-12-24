package web

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/project"
	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"
)

const siteTestSecret = "a secret that only tests use"

type siteSettings struct{}

func (siteSettings) Validate() error { return nil }

// siteApp is a project app with a check and routes, each optional.
type siteApp struct {
	check  func(context.Context) error
	routes func(chi.Router, RuntimeServices)
}

func (siteApp) Name() string { return "shop" }

func (app siteApp) Checks() []project.Check {
	if app.check == nil {
		return nil
	}
	return []project.Check{{Name: "ready", Run: app.check}}
}

func (app siteApp) RoutesWithServices(router chi.Router, services RuntimeServices) {
	if app.routes != nil {
		app.routes(router, services)
	}
}

// siteOf is a complete site over the database, with the given apps after auth.
func siteOf(t *testing.T, config database.Config, apps ...project.App) Site {
	t.Helper()
	configured, err := project.New(siteSettings{}, append([]project.App{auth.App}, apps...)...)
	if err != nil {
		t.Fatal(err)
	}
	return Site{
		Project:  configured,
		Database: config,
		Secret:   siteTestSecret,
		Sessions: SessionConfig{CookieName: "godjango_session", Lifetime: time.Hour},
		CSRF:     CSRFConfig{CookieName: "godjango_csrf"},
		Middleware: func(services SiteServices) []Middleware {
			return []Middleware{
				RequestID(),
				Recover(),
				services.Sessions.Middleware,
				services.CSRF.Middleware,
				Authentication(services.Users, services.SessionSecret),
			}
		},
		SendReset: func(context.Context, ResetMessage) error { return nil },
		// Hashing a password can take longer than the default timeouts on a busy
		// machine. TestSiteTimeouts covers the defaults.
		Timeouts: Timeouts{ReadHeader: time.Hour, Read: time.Hour, Write: time.Hour, Shutdown: time.Hour},
	}
}

// siteSQLiteFile is the address of a database file that does not exist yet.
func siteSQLiteFile(t *testing.T) (database.Config, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "site.sqlite")
	return database.DefaultSQLiteConfig("sqlite:" + file), file
}

// siteMigrated are migrated databases of every dialect the run has.
func siteMigrated() map[string]func(*testing.T) database.Config {
	configs := map[string]func(*testing.T) database.Config{
		"sqlite": func(t *testing.T) database.Config {
			config, _ := siteSQLiteFile(t)
			siteMigrate(t, config)
			return config
		},
	}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		configs["postgres"] = func(t *testing.T) database.Config {
			ctx := context.Background()
			base := testdb.PostgresDSN(t)
			admin, err := database.Open(ctx, database.DefaultConfig(base))
			if err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("godjango_site_%d", time.Now().UnixNano())
			if _, err := admin.Bun().ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := admin.Bun().ExecContext(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
					t.Error(err)
				}
				_ = admin.Close()
			})
			parsed, err := url.Parse(base)
			if err != nil {
				t.Fatal(err)
			}
			parsed.Path = "/" + name
			config := database.DefaultConfig(parsed.String())
			siteMigrate(t, config)
			return config
		}
	}
	return configs
}

func siteMigrate(t *testing.T, config database.Config) {
	t.Helper()
	db, err := database.Open(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testdb.Migrate(t, db, auth.App)
}

// siteServer is a site that is serving.
type siteServer struct {
	// line is what Run printed, base the address in it.
	line, base string
	stop       context.CancelFunc
	done       chan error
}

// siteStart runs the site until the test ends and waits for it to listen.
func siteStart(t *testing.T, site Site, args ...string) *siteServer {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	server := &siteServer{stop: stop, done: make(chan error, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		err := site.Run(ctx, args, writer)
		_ = writer.Close()
		server.done <- err
	}()
	t.Cleanup(func() {
		stop()
		<-finished
	})
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatalf("Run = %v before it listened", <-server.done)
	}
	server.line = line
	server.base = strings.TrimSuffix(strings.TrimPrefix(line, "Listening on "), "/\n")
	return server
}

// siteFreePort is a port nothing listens on.
func siteFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}

func siteListening(address string) bool {
	connection, err := net.Dial("tcp", address)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func siteExists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// siteVisitor is a client with cookies that follows no redirect.
func siteVisitor(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func siteGet(t *testing.T, client *http.Client, address string) (*http.Response, string) {
	t.Helper()
	response, err := client.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response, string(body)
}

// siteSubmit posts a form with the CSRF token of the account page at path.
func siteSubmit(t *testing.T, client *http.Client, base, path string, form url.Values) *http.Response {
	t.Helper()
	page, _ := siteGet(t, client, base+"/accounts/login/")
	form.Set("csrf_token", page.Header.Get("X-CSRF-Token"))
	response, err := client.PostForm(base+path, form)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	return response
}

// A site that is refused leaves no database file behind and opens no port.
func TestSiteRunRefusesAConfigurationBeforeAnythingHappens(t *testing.T) {
	broken := errors.New("the warehouse is closed")
	for name, breakIt := range map[string]func(*Site, *[]string){
		"no project":             func(site *Site, _ *[]string) { site.Project = nil },
		"no database address":    func(site *Site, _ *[]string) { site.Database.DSN = "" },
		"no secret":              func(site *Site, _ *[]string) { site.Secret = "" },
		"no middleware":          func(site *Site, _ *[]string) { site.Middleware = nil },
		"no reset sender":        func(site *Site, _ *[]string) { site.SendReset = nil },
		"stateless path":         func(site *Site, _ *[]string) { site.StatelessPaths = StatelessPaths{"api"} },
		"session cookie name":    func(site *Site, _ *[]string) { site.Sessions.CookieName = "a b" },
		"session lifetime":       func(site *Site, _ *[]string) { site.Sessions.Lifetime = 0 },
		"CSRF cookie name":       func(site *Site, _ *[]string) { site.CSRF.CookieName = "" },
		"two arguments":          func(_ *Site, args *[]string) { *args = []string{"127.0.0.1:0", "127.0.0.1:0"} },
		"an empty argument":      func(_ *Site, args *[]string) { *args = []string{""} },
		"port below the range":   func(site *Site, _ *[]string) { site.Port = -1 },
		"port above the range":   func(site *Site, _ *[]string) { site.Port = 65536 },
		"bad port beside an arg": func(site *Site, args *[]string) { site.Port, *args = 70000, []string{"127.0.0.1:0"} },
		"a failing check": func(site *Site, _ *[]string) {
			configured, err := project.New(siteSettings{}, auth.App, siteApp{
				check: func(context.Context) error { return broken },
			})
			if err != nil {
				t.Fatal(err)
			}
			site.Project = configured
		},
	} {
		t.Run(name, func(t *testing.T) {
			config, file := siteSQLiteFile(t)
			site := siteOf(t, config)
			args := []string{"127.0.0.1:0"}
			if site.Middleware != nil {
				site.Middleware = func(SiteServices) []Middleware {
					t.Error("Middleware was called")
					return nil
				}
			}
			breakIt(&site, &args)
			var output strings.Builder
			// A site that is not refused would serve until the context ends.
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			err := site.Run(ctx, args, &output)
			if err == nil {
				t.Fatal("Run() = nil, want an error")
			}
			if name == "a failing check" && !errors.Is(err, broken) {
				t.Errorf("Run() = %v", err)
			}
			if siteExists(file) {
				t.Errorf("Run() = %v, and the database file was created", err)
			}
			if output.Len() != 0 {
				t.Errorf("output = %q", output.String())
			}
		})
	}
}

func TestSiteRunStartsInOrder(t *testing.T) {
	config, file := siteSQLiteFile(t)
	address := fmt.Sprintf("127.0.0.1:%d", siteFreePort(t))
	var steps []string
	step := func(name string, database bool) {
		steps = append(steps, name)
		if siteExists(file) != database {
			t.Errorf("at %s the database file exists: %v", name, !database)
		}
		if siteListening(address) {
			t.Errorf("at %s the port is already open", name)
		}
	}
	site := siteOf(t, config, siteApp{check: func(context.Context) error {
		step("check", false)
		return nil
	}})
	chain := site.Middleware
	site.Middleware = func(services SiteServices) []Middleware {
		step("middleware", true)
		return chain(services)
	}
	site.Routes = func(chi.Router, RuntimeServices) error {
		step("routes", true)
		return nil
	}
	server := siteStart(t, site, address)
	if got := strings.Join(steps, " "); got != "check middleware routes" {
		t.Errorf("steps = %q", got)
	}
	if server.line != "Listening on http://"+address+"/\n" || !siteListening(address) {
		t.Errorf("line = %q", server.line)
	}
}

func TestSiteRunOpensNoPortWithoutADatabase(t *testing.T) {
	site := siteOf(t, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(t.TempDir(), "missing", "site.sqlite")))
	site.Middleware = func(SiteServices) []Middleware {
		t.Error("Middleware was called")
		return nil
	}
	var output strings.Builder
	err := site.Run(context.Background(), []string{"127.0.0.1:0"}, &output)
	if !errors.Is(err, database.ErrConnect) || output.Len() != 0 {
		t.Errorf("Run() = %v, output %q", err, output.String())
	}
}

func TestSiteRunClosesTheDatabaseWhenItCannotStart(t *testing.T) {
	refused := errors.New("no routes today")
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	for name, test := range map[string]struct {
		routes  error
		address string
	}{
		"routes fail":       {routes: refused, address: "127.0.0.1:0"},
		"the port is taken": {address: taken.Addr().String()},
	} {
		t.Run(name, func(t *testing.T) {
			config, _ := siteSQLiteFile(t)
			site := siteOf(t, config)
			var opened *database.DB
			site.Routes = func(_ chi.Router, services RuntimeServices) error {
				opened = services.Database
				return test.routes
			}
			var output strings.Builder
			err := site.Run(context.Background(), []string{test.address}, &output)
			if err == nil || (test.routes != nil && !errors.Is(err, refused)) || output.Len() != 0 {
				t.Errorf("Run() = %v, output %q", err, output.String())
			}
			if opened == nil || opened.Bun().PingContext(context.Background()) == nil {
				t.Error("the database is still open")
			}
		})
	}
}

func TestSiteAddress(t *testing.T) {
	for _, test := range []struct {
		port int
		args []string
		want string
	}{
		{want: "127.0.0.1:8000"},
		{port: 1, want: ":1"},
		{port: 65535, want: ":65535"},
		{args: []string{"localhost:9"}, want: "localhost:9"},
		{port: 8080, args: []string{"127.0.0.1:9"}, want: "127.0.0.1:9"},
	} {
		got, err := Site{Port: test.port}.address(test.args)
		if err != nil || got != test.want {
			t.Errorf("address(port %d, %q) = %q, %v; want %q", test.port, test.args, got, err, test.want)
		}
	}
}

func TestSitePrintsTheAddressItIsBoundTo(t *testing.T) {
	for _, test := range []struct {
		address net.TCPAddr
		want    string
	}{
		{net.TCPAddr{IP: net.IPv6unspecified, Port: 8}, "0.0.0.0:8"},
		{net.TCPAddr{IP: net.IPv4zero, Port: 8}, "0.0.0.0:8"},
		{net.TCPAddr{IP: net.IPv6loopback, Port: 8}, "[::1]:8"},
		{net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8}, "127.0.0.1:8"},
	} {
		if got := listeningAddress(&test.address); got != test.want {
			t.Errorf("listeningAddress(%v) = %q, want %q", test.address, got, test.want)
		}
	}
}

func TestSiteListensOnEveryInterfaceForAPortThatIsSet(t *testing.T) {
	config, _ := siteSQLiteFile(t)
	site := siteOf(t, config)
	site.Port = siteFreePort(t)
	server := siteStart(t, site)
	if want := fmt.Sprintf("Listening on http://0.0.0.0:%d/\n", site.Port); server.line != want {
		t.Errorf("line = %q, want %q", server.line, want)
	}
	response, _ := siteGet(t, siteVisitor(t), fmt.Sprintf("http://127.0.0.1:%d/healthz", site.Port))
	if response.StatusCode != http.StatusNoContent {
		t.Errorf("healthz = %d", response.StatusCode)
	}
}

func TestSiteHealthCheckPassesNoMiddleware(t *testing.T) {
	config, _ := siteSQLiteFile(t)
	site := siteOf(t, config)
	site.Middleware = func(SiteServices) []Middleware {
		return []Middleware{func(http.Handler) http.Handler {
			return http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				response.WriteHeader(http.StatusTeapot)
			})
		}}
	}
	server := siteStart(t, site, "127.0.0.1:0")
	client := siteVisitor(t)
	for path, want := range map[string]int{
		"/healthz": http.StatusNoContent, "/": http.StatusTeapot, "/healthz/x": http.StatusTeapot,
	} {
		if response, _ := siteGet(t, client, server.base+path); response.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, response.StatusCode, want)
		}
	}
	response, err := client.Head(server.base + "/healthz")
	if err != nil || response.StatusCode != http.StatusNoContent {
		t.Fatalf("HEAD /healthz = %v, %v", response, err)
	}
	response, err = client.Post(server.base+"/healthz", "text/plain", nil)
	if err != nil || response.StatusCode != http.StatusTeapot {
		t.Errorf("POST /healthz = %v, %v", response, err)
	}
}

// Apps register first, then the account pages, then Routes, so that each can
// replace a route of the ones before.
func TestSiteRoutesAreRegisteredAfterAppsAndAccountPages(t *testing.T) {
	config, _ := siteSQLiteFile(t)
	answer := func(text string) http.HandlerFunc {
		return func(response http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(response, text) }
	}
	site := siteOf(t, config, siteApp{routes: func(router chi.Router, _ RuntimeServices) {
		router.Get("/from-the-app", answer("app"))
		router.Get("/accounts/password-change/done/", answer("app"))
	}})
	site.Routes = func(router chi.Router, _ RuntimeServices) error {
		router.Get("/from-the-project", answer("project"))
		router.Get("/accounts/password-reset/done/", answer("project"))
		return nil
	}
	server := siteStart(t, site, "127.0.0.1:0")
	for path, want := range map[string]string{
		"/from-the-app":                   "app",
		"/from-the-project":               "project",
		"/accounts/password-change/done/": "Password changed.",
		"/accounts/password-reset/done/":  "project",
	} {
		if _, body := siteGet(t, siteVisitor(t), server.base+path); body != want {
			t.Errorf("GET %s = %q, want %q", path, body, want)
		}
	}
}

func TestSiteServices(t *testing.T) {
	for dialect, migrated := range siteMigrated() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			var ofApp, ofRoutes RuntimeServices
			var ofMiddleware SiteServices
			var hooked atomic.Int32
			var message atomic.Pointer[ResetMessage]
			site := siteOf(t, migrated(t), siteApp{routes: func(_ chi.Router, services RuntimeServices) {
				ofApp = services
			}})
			site.AuthStoreOptions = []auth.StoreOption{auth.WithUserCreatedHook(
				func(context.Context, bun.IDB, *auth.User) error {
					hooked.Add(1)
					return nil
				})}
			chain := site.Middleware
			site.Middleware = func(services SiteServices) []Middleware {
				ofMiddleware = services
				return chain(services)
			}
			site.SendReset = func(_ context.Context, sent ResetMessage) error {
				message.Store(&sent)
				return nil
			}
			site.RedirectHosts = []string{"docs.example.com"}
			site.Routes = func(router chi.Router, services RuntimeServices) error {
				ofRoutes = services
				router.Get("/enter", func(response http.ResponseWriter, request *http.Request) {
					user, err := services.AuthStore.UserByUsername(request.Context(), "alice")
					if err == nil {
						err = services.Login(request, user)
					}
					if err != nil {
						http.Error(response, err.Error(), http.StatusTeapot)
					}
				})
				router.Get("/me", func(response http.ResponseWriter, request *http.Request) {
					if user, ok := CurrentUser(request); ok {
						_, _ = io.WriteString(response, user.Username)
					}
				})
				return nil
			}
			server := siteStart(t, site, "127.0.0.1:0")

			for name, services := range map[string]RuntimeServices{"apps": ofApp, "Routes": ofRoutes} {
				if services.Database == nil || services.Users == nil || services.AuthStore == nil || services.Login == nil {
					t.Fatalf("services of %s = %+v", name, services)
				}
			}
			if ofMiddleware.Sessions == nil || ofMiddleware.CSRF == nil || ofMiddleware.Users != AuthBackend(ofRoutes.Users) {
				t.Fatalf("SiteServices = %+v", ofMiddleware)
			}
			// The derivation is the one generated servers have used, so that
			// signed-in users stay signed in.
			sessionKey := sha256.Sum256([]byte("session\x00" + siteTestSecret))
			if string(ofMiddleware.SessionSecret) != string(sessionKey[:]) {
				t.Error("the session key is not sha256(\"session\\x00\" + Secret)")
			}

			password := "long-enough-1"
			created, err := ofRoutes.Users.CreateUser(ctx, auth.CreateUserOptions{
				Username: "alice", Email: "alice@example.com", Password: &password,
			})
			if err != nil {
				t.Fatal(err)
			}
			if hooked.Load() != 1 {
				t.Errorf("the store option's hook ran %d times, want 1", hooked.Load())
			}

			visitor := siteVisitor(t)
			if response, body := siteGet(t, visitor, server.base+"/enter"); response.StatusCode != http.StatusOK {
				t.Fatalf("Login: %d %q", response.StatusCode, body)
			}
			if _, body := siteGet(t, visitor, server.base+"/me"); body != "alice" {
				t.Errorf("signed in as %q, want alice", body)
			}
			stored, err := ofRoutes.Users.UserByID(ctx, created.ID)
			if err != nil || stored.LastLogin == nil {
				t.Errorf("Login did not record the login: %v", err)
			}

			response := siteSubmit(t, siteVisitor(t), server.base, "/accounts/password-reset/",
				url.Values{"email": {"alice@example.com"}})
			sent := message.Load()
			if response.StatusCode != http.StatusSeeOther || sent == nil {
				t.Fatalf("reset = %d, message %v", response.StatusCode, sent)
			}
			resetKey := sha256.Sum256([]byte("password-reset\x00" + siteTestSecret))
			generator := auth.ResetTokenGenerator{Secret: resetKey[:], Timeout: 24 * time.Hour}
			if !generator.Check(sent.User, sent.Token) {
				t.Error("the reset token is not signed with sha256(\"password-reset\\x00\" + Secret)")
			}

			next := "https://docs.example.com/a"
			response = siteSubmit(t, siteVisitor(t), server.base, "/accounts/login/",
				url.Values{"username": {"alice"}, "password": {password}, "next": {next}})
			if got := response.Header.Get("Location"); got != next {
				t.Errorf("sign-in with next=%q goes to %q, want it followed", next, got)
			}
		})
	}
}

func TestSiteCanSwitchSignupOff(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		config, _ := siteSQLiteFile(t)
		site := siteOf(t, config)
		site.DisableSignup = disabled
		server := siteStart(t, site, "127.0.0.1:0")
		want := http.StatusOK
		if disabled {
			want = http.StatusNotFound
		}
		if response, _ := siteGet(t, siteVisitor(t), server.base+"/accounts/signup/"); response.StatusCode != want {
			t.Errorf("DisableSignup=%v: GET /accounts/signup/ = %d, want %d", disabled, response.StatusCode, want)
		}
	}
}

func TestSiteRunServesUntilTheContextEnds(t *testing.T) {
	for name, shutdown := range map[string]time.Duration{"a shutdown timeout": time.Hour, "no shutdown timeout": -1} {
		t.Run(name, func(t *testing.T) { siteServeAndStop(t, shutdown) })
	}
}

// siteServeAndStop ends the context while a request is open.
func siteServeAndStop(t *testing.T, shutdown time.Duration) {
	t.Helper()
	config, _ := siteSQLiteFile(t)
	site := siteOf(t, config)
	site.Timeouts.Shutdown = shutdown
	entered, release := make(chan struct{}), make(chan struct{})
	var opened *database.DB
	site.Routes = func(router chi.Router, services RuntimeServices) error {
		opened = services.Database
		router.Get("/slow", func(response http.ResponseWriter, request *http.Request) {
			close(entered)
			<-release
			// The database stays open while requests are finishing.
			if err := services.Database.Bun().PingContext(request.Context()); err != nil {
				response.WriteHeader(http.StatusTeapot)
			}
		})
		return nil
	}
	server := siteStart(t, site, "127.0.0.1:0")
	address := strings.TrimPrefix(server.base, "http://")
	answered := make(chan int, 1)
	go func() {
		response, err := http.Get(server.base + "/slow")
		if err != nil {
			answered <- 0
			return
		}
		response.Body.Close()
		answered <- response.StatusCode
	}()
	<-entered
	server.stop()
	// Shutdown closes the listener first.
	for siteListening(address) {
		time.Sleep(time.Millisecond)
	}
	select {
	case err := <-server.done:
		t.Fatalf("Run() = %v while a request was open", err)
	default:
	}
	close(release)
	if status := <-answered; status != http.StatusOK {
		t.Errorf("the open request was answered with %d", status)
	}
	if err := <-server.done; err != nil {
		t.Errorf("Run() = %v, want nil", err)
	}
	if opened.Bun().PingContext(context.Background()) == nil {
		t.Error("the database is still open")
	}
}

func TestSiteShutdownTimeoutIsUsed(t *testing.T) {
	config, _ := siteSQLiteFile(t)
	site := siteOf(t, config)
	site.Timeouts.Shutdown = time.Millisecond
	entered, release := make(chan struct{}), make(chan struct{})
	site.Routes = func(router chi.Router, _ RuntimeServices) error {
		router.Get("/stuck", func(http.ResponseWriter, *http.Request) {
			close(entered)
			<-release
		})
		return nil
	}
	server := siteStart(t, site, "127.0.0.1:0")
	go func() {
		if response, err := http.Get(server.base + "/stuck"); err == nil {
			response.Body.Close()
		}
	}()
	<-entered
	server.stop()
	// The request never finishes by itself, so only the timeout ends Run.
	err := <-server.done
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Run() = %v, want the shutdown deadline", err)
	}
}

func TestSiteTimeouts(t *testing.T) {
	handler := http.NewServeMux()
	standard := Server{
		Handler:           handler,
		ShutdownTimeout:   10 * time.Second,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if got := (Timeouts{}).server(handler); got != standard {
		t.Errorf("zero Timeouts = %+v", got)
	}
	replaced := Timeouts{ReadHeader: 1, Read: 2, Write: 3, Idle: 4, Shutdown: 5}.server(handler)
	want := Server{Handler: handler, ReadHeaderTimeout: 1, ReadTimeout: 2, WriteTimeout: 3, IdleTimeout: 4, ShutdownTimeout: 5}
	if replaced != want {
		t.Errorf("positive Timeouts = %+v", replaced)
	}
	off := Timeouts{ReadHeader: -1, Read: -1, Write: -1, Idle: -1, Shutdown: -1}.server(handler)
	// net/http has no timeout for a negative value; Server needs one so long
	// that it never ends.
	if off.ReadHeaderTimeout >= 0 || off.ReadTimeout >= 0 || off.WriteTimeout >= 0 || off.IdleTimeout >= 0 ||
		off.ShutdownTimeout < 100*365*24*time.Hour {
		t.Errorf("negative Timeouts = %+v", off)
	}
}
