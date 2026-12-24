package management

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func cliResolved(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// Settings are loaded from the project's root, and a compiled program without
// the source tree loads them from where it is started.
func TestCLISettingsDirectory(t *testing.T) {
	root := newFixtureProject(t, "example.com/bookshelf", map[string]string{
		"apps/books/books.go": "package books\n",
	})
	outside := t.TempDir()
	// A directory of that name marks nothing.
	if err := os.Mkdir(filepath.Join(outside, ProjectMarker), 0o755); err != nil {
		t.Fatal(err)
	}
	for start, want := range map[string]string{
		root:                                 root,
		filepath.Join(root, "apps", "books"): root,
		outside:                              outside,
	} {
		t.Chdir(start)
		got, err := SettingsDirectory()
		if err != nil {
			t.Fatalf("from %s: %v", start, err)
		}
		if cliResolved(t, got) != cliResolved(t, want) {
			t.Errorf("from %s: %s, want %s", start, got, want)
		}
	}
}

func TestCLIRunDevelopmentServer(t *testing.T) {
	root := newFixtureProject(t, "example.com/bookshelf", map[string]string{
		"apps/books/books.go": "package books\n",
		"cmd/server/main.go": `package main

import (
	"fmt"
	"os"
	"strconv"
)

func main() {
	fmt.Println("served", os.Args[1:])
	status, _ := strconv.Atoi(os.Getenv("CLI_SERVER_STATUS"))
	os.Exit(status)
}
`,
	})
	t.Chdir(filepath.Join(root, "apps", "books"))
	serve := func(port int, args ...string) (string, error) {
		var output, errorOutput bytes.Buffer
		err := RunDevelopmentServer(context.Background(), port, args,
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
		return strings.TrimSpace(output.String()), err
	}
	for _, test := range []struct {
		port int
		args []string
		want string
	}{
		{port: 0, want: "served [127.0.0.1:8000]"},
		{port: 1, want: "served [127.0.0.1:1]"},
		{port: 9123, want: "served [127.0.0.1:9123]"},
		{port: 65535, want: "served [127.0.0.1:65535]"},
		// The address given wins, also over a PORT that could not be used.
		{port: 9123, args: []string{"0.0.0.0:9000"}, want: "served [0.0.0.0:9000]"},
		{port: -1, args: []string{":0"}, want: "served [:0]"},
	} {
		if got, err := serve(test.port, test.args...); err != nil || got != test.want {
			t.Errorf("port %d, %q: %q, %v; want %q", test.port, test.args, got, err, test.want)
		}
	}
	for _, port := range []int{-1, 65536} {
		got, err := serve(port)
		if got != "" || err == nil || !strings.Contains(err.Error(), strconv.Itoa(port)) {
			t.Errorf("port %d: %q, %v; want it refused", port, got, err)
		}
	}
	var exitErr *ExitError
	if got, err := serve(0, ":8000", ":8001"); got != "" || !errors.As(err, &exitErr) || exitErr.Code != ExitUsage {
		t.Errorf("two addresses: %q, %v; want wrong usage", got, err)
	}
	t.Setenv("CLI_SERVER_STATUS", "3")
	if _, err := serve(0); !errors.As(err, &exitErr) || exitErr.Code != 3 {
		t.Errorf("a server that fails: %v; want its status", err)
	}
	t.Chdir(t.TempDir())
	if got, err := serve(0); got != "" || !errors.Is(err, ErrProjectNotFound) {
		t.Errorf("outside a project: %q, %v", got, err)
	}
}
