package management

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const genSecret = "0123456789abcdef0123456789abcdef"

func genSignIn(t *testing.T, server runningServer, username, password string) {
	t.Helper()
	_, page := server.get(t, "/accounts/login/")
	token := csrfField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("no login form: %s", page)
	}
	response, err := server.client.PostForm(server.base+"/accounts/login/", url.Values{
		"username": {username}, "password": {password}, "csrf_token": {token[1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign in = %d\n%s", response.StatusCode, server.logs.String())
	}
}

func TestGeneratedHomePageSaysWhoIsSignedIn(t *testing.T) {
	t.Parallel()
	genExerciseHomePage(t, generateShape(t, projectShape{"sqlite", false}), nil)
}

// genExerciseHomePage migrates the project, starts its server with env added and
// signs in and out again, reading the home page in between.
func genExerciseHomePage(t *testing.T, root string, env []string) {
	t.Helper()
	manage(t, root, "", env, "migrate")
	manage(t, root, "correct horse battery\n", env, "createsuperuser", "--username", "rosa", "--email", "rosa@example.com", "--password-stdin")
	server := startGeneratedServer(t, root, env)

	response, page := server.get(t, "/")
	if response.StatusCode != http.StatusOK || !strings.Contains(page, "<h1>bookshelf</h1>") ||
		!strings.Contains(page, "You are not signed in.") || !strings.Contains(page, `href="/accounts/login/"`) ||
		strings.Contains(page, "/accounts/logout/") {
		t.Fatalf("signed out, GET / = %d\n%s", response.StatusCode, page)
	}
	if got := response.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	head, err := server.client.Head(server.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	head.Body.Close()
	if head.StatusCode != http.StatusOK {
		t.Errorf("HEAD / = %d", head.StatusCode)
	}

	genSignIn(t, server, "rosa", "correct horse battery")
	response, page = server.get(t, "/")
	if response.StatusCode != http.StatusOK || !strings.Contains(page, "Signed in as rosa.") ||
		!strings.Contains(page, `action="/accounts/logout/"`) || strings.Contains(page, "You are not signed in.") {
		t.Fatalf("signed in, GET / = %d\n%s", response.StatusCode, page)
	}
	token := csrfField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("the sign-out form has no token: %s", page)
	}
	response, err = server.client.PostForm(server.base+"/accounts/logout/", url.Values{"csrf_token": {token[1]}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/" {
		t.Fatalf("sign out = %d %q", response.StatusCode, response.Header.Get("Location"))
	}
	if _, page = server.get(t, "/"); !strings.Contains(page, "You are not signed in.") {
		t.Fatalf("still signed in after signing out:\n%s", page)
	}
}

// The home page is registered only when no app answers GET /.
func TestGeneratedHomePageGivesWayToAnAppThatAnswersRoot(t *testing.T) {
	for _, test := range []struct {
		name, routes, want string
	}{
		{
			name:   "a route",
			routes: `router.Get("/", func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte("the app's page")) })`,
			want:   "the app's page",
		},
		{
			name:   "a wildcard",
			routes: `router.Get("/*", func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte("the app's page")) })`,
			want:   "the app's page",
		},
		{
			name: "a mounted router with a page at its root",
			routes: `router.Route("/", func(mounted chi.Router) {
		mounted.Get("/", func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte("the app's page")) })
	})`,
			want: "the app's page",
		},
		{
			name: "a mounted router without one",
			routes: `router.Route("/", func(mounted chi.Router) {
		mounted.Get("/about/", func(response http.ResponseWriter, _ *http.Request) { _, _ = response.Write([]byte("about")) })
	})`,
			want: "<h1>bookshelf</h1>",
		},
		{
			name:   "only a POST",
			routes: `router.Post("/", func(http.ResponseWriter, *http.Request) {})`,
			want:   "<h1>bookshelf</h1>",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			root := generateShape(t, projectShape{"sqlite", false})
			if err := (Scaffolder{}).StartApp(root, "front"); err != nil {
				t.Fatal(err)
			}
			source := "package front\n\nimport (\n\t\"net/http\"\n\n\t\"github.com/go-chi/chi/v5\"\n)\n\nfunc (*App) Routes(router chi.Router) {\n\t" + test.routes + "\n}\n"
			genWrite(t, root, "apps/front/routes.go", source)
			server := startGeneratedServer(t, root, nil)
			response, page := server.get(t, "/")
			if response.StatusCode != http.StatusOK || !strings.Contains(page, test.want) {
				t.Fatalf("GET / = %d, want %q\n%s", response.StatusCode, test.want, page)
			}
		})
	}
}

// A project with organizations builds its users the same way in the server and
// in its commands, logs invitations and can give an organization an owner.
func TestGeneratedOrganizationsServerAndCommands(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", true})
	manage(t, root, "", nil, "migrate")
	manage(t, root, "correct horse battery\n", nil, "createsuperuser", "--username", "rosa", "--email", "rosa@example.com", "--password-stdin")
	server, logs := genStartServer(t, root, "invitation created")

	// Signing up on the server gives a personal organization.
	_, page := server.get(t, "/accounts/signup/")
	token := csrfField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("no sign-up form: %s", page)
	}
	response, err := server.client.PostForm(server.base+"/accounts/signup/", url.Values{
		"username": {"noor"}, "email": {"noor@example.com"},
		"password1": {"correct horse battery"}, "password2": {"correct horse battery"},
		"csrf_token": {token[1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	response, page = server.get(t, "/o/noor/")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("the personal organization of a new account: %d\n%s\n%s", response.StatusCode, page, logs)
	}

	_, page = server.get(t, "/o/noor/invitations/")
	token = csrfField.FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("no invitation form: %s", page)
	}
	response, err = server.client.PostForm(server.base+"/o/noor/invitations/", url.Values{
		"email": {"new@example.com"}, "role": {"member"}, "csrf_token": {token[1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()

	if got := manage(t, root, "", nil, "setorgowner", "noor", "rosa"); !strings.Contains(got, "rosa is an owner of noor.") {
		t.Errorf("setorgowner: %s", got)
	}
	binary := filepath.Join(t.TempDir(), "manage")
	runGo(t, root, "build", "-o", binary, "./cmd/manage")
	for _, test := range []struct {
		args []string
		want int
	}{
		{[]string{"setorgowner", "nowhere", "rosa"}, ExitFailure},
		{[]string{"setorgowner", "noor", "nobody"}, ExitFailure},
		{[]string{"setorgowner", "noor"}, ExitUsage},
	} {
		command := exec.Command(binary, test.args...)
		command.Dir = root
		command.Env = withoutEnv(os.Environ(), "DATABASE_URL")
		output, err := command.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != test.want {
			t.Errorf("manage %v: %v, want status %d\n%s", test.args, err, test.want, output)
		}
	}

	// The invitation was made and its link logged.
	select {
	case <-logs.seen:
	case <-time.After(30 * time.Second):
		t.Fatalf("the invitation was not logged:\n%s", logs)
	}
	if got := logs.String(); !strings.Contains(got, "new@example.com") {
		t.Errorf("the log does not name the invited address:\n%s", got)
	}
}

// genWatch collects the output of a server and closes seen when the text it
// waits for has been written.
type genWatch struct {
	mu    sync.Mutex
	text  bytes.Buffer
	wait  string
	seen  chan struct{}
	found bool
}

func (watch *genWatch) Write(p []byte) (int, error) {
	watch.mu.Lock()
	defer watch.mu.Unlock()
	watch.text.Write(p)
	if !watch.found && strings.Contains(watch.text.String(), watch.wait) {
		watch.found = true
		close(watch.seen)
	}
	return len(p), nil
}

func (watch *genWatch) String() string {
	watch.mu.Lock()
	defer watch.mu.Unlock()
	return watch.text.String()
}

// genStartServer builds and runs the project's server like
// startGeneratedServer, with output that can be read while it runs.
func genStartServer(t *testing.T, root, wait string) (runningServer, *genWatch) {
	t.Helper()
	binary := buildServer(t, root)
	address := "127.0.0.1:" + freePort(t)
	output := &genWatch{wait: wait, seen: make(chan struct{})}
	command := exec.Command(binary, address)
	command.Dir = root
	command.Env = append(withoutEnv(os.Environ(), "DATABASE_URL"), "SESSION_SECRET="+genSecret, "DEBUG=true")
	command.Stdout, command.Stderr = output, output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	if !answers(address) {
		t.Fatalf("the server did not start:\n%s", output)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return runningServer{
		base:   "http://" + address,
		logs:   &bytes.Buffer{},
		client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, output
}

// genListening cancels once the server says where it listens.
type genListening struct {
	mu     sync.Mutex
	text   bytes.Buffer
	cancel context.CancelFunc
}

func (output *genListening) Write(p []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	output.text.Write(p)
	if strings.Contains(output.text.String(), "Listening on") && strings.Contains(output.text.String(), "/\n") {
		output.cancel()
	}
	return len(p), nil
}

func (output *genListening) String() string {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.text.String()
}

// runserver is for development: PORT picks the port, never the interfaces.
func TestGeneratedRunserverStaysOnTheLoopbackInterface(t *testing.T) {
	root := generateShape(t, projectShape{"sqlite", false})
	port := freePort(t)
	t.Setenv("SESSION_SECRET", genSecret)
	t.Setenv("DATABASE_URL", "sqlite:./db.sqlite")
	t.Setenv("PORT", port)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	output := &genListening{cancel: cancel}
	ExecuteGlobal(ctx, []string{"runserver"}, GlobalOptions{WorkingDirectory: root}, Streams{Out: output, Err: output})
	if want := "Listening on http://127.0.0.1:" + port + "/\n"; !strings.Contains(output.String(), want) {
		t.Fatalf("runserver said %q, want %q", output.String(), want)
	}
}

// A compiled manage and server program need no source tree: they read the
// environment, and a .env file next to them when there is one.
func TestGeneratedProgramsRunWithoutTheSourceTree(t *testing.T) {
	t.Parallel()
	root := generateShape(t, projectShape{"sqlite", false})
	built := t.TempDir()
	runGo(t, root, "build", "-o", built+string(filepath.Separator), "./cmd/manage", "./cmd/server")
	deployed := t.TempDir()
	address := "127.0.0.1:" + freePort(t)
	genWrite(t, deployed, ".env", "SESSION_SECRET="+genSecret+"\nDATABASE_URL=sqlite:./deployed.sqlite\n")

	migrate := exec.Command(filepath.Join(built, "manage"), "migrate")
	migrate.Dir = deployed
	migrate.Env = withoutEnv(os.Environ(), "DATABASE_URL", "SESSION_SECRET", "PORT", "DEBUG")
	if output, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("migrate: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(deployed, "deployed.sqlite")); err != nil {
		t.Fatalf("the .env file next to the program was not read: %v", err)
	}
	output := runBinary(t, filepath.Join(built, "server"), deployed, nil, address)
	if !answers(address) {
		t.Fatalf("the server does not start: %s", output)
	}
}
