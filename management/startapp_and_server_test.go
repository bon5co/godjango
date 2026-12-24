package management

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// README.md and docs/management-cli.md call apps.go and commands.go "the
// explicit app and command registries". Registering a third-party app or a
// project command there is what the docs invite; the next startapp must not
// throw the line away.
func TestStartAppKeepsHandWrittenRegistrations(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		ProjectMarker: "module=bookshelf\n",
		"go.mod":      "module bookshelf\n\ngo 1.26.5\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, directory := range []string{"apps", "internal/project"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(root, "internal", "project", "apps.go")
	commands := filepath.Join(root, "internal", "project", "commands.go")
	edit := func(path, old, next string) {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), old) {
			t.Fatalf("%s has no %q: %s", path, old, content)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(content), old, next, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit(apps, "auth.App,", "auth.App,\n\t\tbilling.App, // third-party app")
	edit(commands, "return registered", "registered = append(registered, nightlyReport())\n\treturn registered")

	err := (Scaffolder{}).StartApp(root, "blog")
	for path, line := range map[string]string{apps: "billing.App", commands: "nightlyReport()"} {
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !strings.Contains(string(content), line) {
			t.Errorf("startapp blog = %v, and %s silently lost the hand-written %q", err, filepath.Base(path), line)
		}
	}
}

func sqliteProject(t *testing.T) string {
	t.Helper()
	framework, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	root, err := (Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: framework, Database: "sqlite"}).
		StartProject(context.Background(), t.TempDir(), "bookshelf")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// startapp either refuses a name or leaves a project that still builds: every
// project command compiles the project first, so a registry that does not
// compile takes the whole CLI down with it.
func TestStartAppNeverLeavesAProjectThatDoesNotBuild(t *testing.T) {
	root := sqliteProject(t)
	registries := map[string][]byte{}
	for _, name := range []string{"apps.go", "commands.go"} {
		path := filepath.Join(root, "internal", "project", name)
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		registries[path] = content
	}
	for _, name := range []string{"auth", "orgs", "management", "gdproject", "services", "registered", "main", "init", "append", "string", "func", "internal", "vendor"} {
		if err := (Scaffolder{}).StartApp(root, name); err != nil {
			t.Logf("startapp %s: refused: %v", name, err)
			if _, statErr := os.Stat(filepath.Join(root, "apps", name)); !os.IsNotExist(statErr) {
				t.Errorf("startapp %s was refused and left apps/%s behind", name, name)
			}
		} else {
			build := exec.Command("go", "build", "./...")
			build.Dir = root
			if output, err := build.CombinedOutput(); err != nil {
				t.Errorf("startapp %s reported success and broke the build: %s", name, firstLine(output))
			}
		}
		if err := os.RemoveAll(filepath.Join(root, "apps", name)); err != nil {
			t.Fatal(err)
		}
		for path, content := range registries {
			if err := os.WriteFile(path, content, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func firstLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return strings.Join(lines[:min(3, len(lines))], " | ")
}

func buildServer(t *testing.T, root string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "server")
	build := exec.Command("go", "build", "-o", binary, "./cmd/server")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return binary
}

func freePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return port
}

func runBinary(t *testing.T, binary, directory string, environment []string, args ...string) *bytes.Buffer {
	t.Helper()
	output := &bytes.Buffer{}
	command := exec.Command(binary, args...)
	command.Dir = directory
	command.Env = append(withoutEnv(os.Environ(), "DATABASE_URL", "SESSION_SECRET", "PORT", "DEBUG"), environment...)
	command.Stdout, command.Stderr = output, output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = command.Wait(); close(done) }()
	t.Cleanup(func() { _ = command.Process.Kill(); <-done })
	return output
}

func answers(address string) bool {
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if response, err := http.Get("http://" + address + "/healthz"); err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			response.Body.Close()
			return true
		}
	}
	return false
}

// docs/http-runtime.md: "Startup loads the complete typed runtime environment
// before opening a listener: ... PORT: optional, default 8000". Platforms hand
// the port over in PORT and nothing else.
func TestServerListensOnPORT(t *testing.T) {
	root := sqliteProject(t)
	port := freePort(t)
	output := runBinary(t, buildServer(t, root), root, []string{"SESSION_SECRET=0123456789abcdef0123456789abcdef", "PORT=" + port})
	if !answers("127.0.0.1:" + port) {
		t.Errorf("PORT=%s: nothing answers there; the server said %q", port, output)
	}
}

// README.md: "production server"; docs/views.md: assets are "embedded in the Go
// binary". A compiled server given its whole configuration in the environment
// must start without the source tree.
func TestServerBinaryStartsWithoutTheSourceTree(t *testing.T) {
	root := sqliteProject(t)
	empty := t.TempDir()
	address := "127.0.0.1:" + freePort(t)
	output := runBinary(t, buildServer(t, root), empty, []string{
		"SESSION_SECRET=0123456789abcdef0123456789abcdef",
		"DATABASE_URL=sqlite:" + filepath.Join(empty, "db.sqlite"),
	}, address)
	if !answers(address) {
		t.Errorf("the binary alone does not start: %s", output)
	}
}

// docs/projects.md: "Generated entry points load the environment, construct
// settings, build the project, and run checks before opening a database,
// starting background work, or listening for HTTP traffic."
func TestServerRunsAppChecksBeforeListening(t *testing.T) {
	root := sqliteProject(t)
	if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "apps", "library", "checks.go"), []byte(`package library

import (
	"context"
	"errors"

	"github.com/bon5co/godjango/project"
)

func (*App) Checks() []project.Check {
	return []project.Check{{Name: "catalog", Run: func(context.Context) error { return errors.New("the catalog is missing") }}}
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	address := "127.0.0.1:" + freePort(t)
	output := runBinary(t, buildServer(t, root), root, []string{"SESSION_SECRET=0123456789abcdef0123456789abcdef"}, address)
	if answers(address) {
		t.Errorf("a failing app check did not stop the server; it said %q", output)
	}
}
