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

	"github.com/bon5co/godjango/internal/knownbug"
)

// README.md and docs/management-cli.md call apps.go and commands.go "the
// explicit app and command registries". Registering a third-party app or a
// project command there is what the docs invite; the next startapp must not
// throw the line away.
func TestIssue50StartAppKeepsHandWrittenRegistrations(t *testing.T) {
	knownbug.Expect(t, 50, "silently lost the hand-written")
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

func knownBugProject(t *testing.T) string {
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
func TestIssue66StartAppNeverLeavesAProjectThatDoesNotBuild(t *testing.T) {
	knownbug.Expect(t, 66, "redeclared in this block")
	root := knownBugProject(t)
	for _, name := range []string{"auth", "management", "gdproject", "services", "registered", "main", "init", "append", "string"} {
		if err := (Scaffolder{}).StartApp(root, name); err != nil {
			t.Logf("startapp %s: refused: %v", name, err)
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
		if err := writeAppRegistry(root, "bookshelf", nil, false); err != nil {
			t.Fatal(err)
		}
	}
}

func firstLine(output []byte) string {
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	return strings.Join(lines[:min(3, len(lines))], " | ")
}

func knownBugServer(t *testing.T, root string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "server")
	build := exec.Command("go", "build", "-o", binary, "./cmd/server")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return binary
}

func knownBugFreePort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	return port
}

func knownBugRun(t *testing.T, binary, directory string, environment []string, args ...string) *bytes.Buffer {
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

func knownBugAnswers(address string) bool {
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
func TestIssue52ServerListensOnPORT(t *testing.T) {
	knownbug.Expect(t, 52, "the server said \"Starting development server at http://127.0.0.1:8000/")
	root := knownBugProject(t)
	port := knownBugFreePort(t)
	output := knownBugRun(t, knownBugServer(t, root), root, []string{"SESSION_SECRET=0123456789abcdef0123456789abcdef", "PORT=" + port})
	if !knownBugAnswers("127.0.0.1:" + port) {
		t.Errorf("PORT=%s: nothing answers there; the server said %q", port, output)
	}
}

// README.md: "production server"; docs/views.md: assets are "embedded in the Go
// binary". A compiled server given its whole configuration in the environment
// must start without the source tree.
func TestIssue52ServerBinaryStartsWithoutTheSourceTree(t *testing.T) {
	knownbug.Expect(t, 52, "the binary alone does not start: godjango: project not found from")
	root := knownBugProject(t)
	empty := t.TempDir()
	address := "127.0.0.1:" + knownBugFreePort(t)
	output := knownBugRun(t, knownBugServer(t, root), empty, []string{
		"SESSION_SECRET=0123456789abcdef0123456789abcdef",
		"DATABASE_URL=sqlite:" + filepath.Join(empty, "db.sqlite"),
	}, address)
	if !knownBugAnswers(address) {
		t.Errorf("the binary alone does not start: %s", output)
	}
}

// docs/projects.md: "Generated entry points load the environment, construct
// settings, build the project, and run checks before opening a database,
// starting background work, or listening for HTTP traffic."
func TestIssue52ServerRunsAppChecksBeforeListening(t *testing.T) {
	knownbug.Expect(t, 52, "a failing app check did not stop the server")
	root := knownBugProject(t)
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
	address := "127.0.0.1:" + knownBugFreePort(t)
	output := knownBugRun(t, knownBugServer(t, root), root, []string{"SESSION_SECRET=0123456789abcdef0123456789abcdef"}, address)
	if knownBugAnswers(address) {
		t.Errorf("a failing app check did not stop the server; it said %q", output)
	}
}
