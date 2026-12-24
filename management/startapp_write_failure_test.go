//go:build unix

package management_test

import (
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bon5co/godjango/management"
)

func turnProject(t *testing.T, apps, commands string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		".godjango":                    "module=bookshelf\nframework=github.com/bon5co/godjango@v1.0.0\n",
		"go.mod":                       "module bookshelf\n\ngo 1.26.12\n",
		"internal/project/apps.go":     apps,
		"internal/project/commands.go": commands,
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const turnCommands = `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command {
	var registered []management.Command
	return registered
}
`

// A write that fails half way (a full disk; here a file size limit) must not
// cost the developer the registry they wrote.
func TestStartAppThatCannotFinishAWriteKeepsTheRegistry(t *testing.T) {
	apps := `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

` + strings.Repeat("// Notes on how this list is kept, written by hand.\n", 1000) + `func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
	}
}
`
	root := turnProject(t, apps, turnCommands)

	signal.Ignore(syscall.SIGXFSZ)
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &before); err != nil {
		t.Fatal(err)
	}
	limited := before
	limited.Cur = 16 << 10
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited); err != nil {
		t.Fatal(err)
	}
	err := management.Scaffolder{}.StartApp(root, "books")
	if restore := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &before); restore != nil {
		t.Fatal(restore)
	}
	if err == nil {
		t.Fatal("StartApp succeeded past the limit")
	}
	left, readErr := os.ReadFile(filepath.Join(root, "internal", "project", "apps.go"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(left) != apps {
		t.Errorf("apps.go has %d bytes after the failure, it had %d; func Apps() still there: %t (error: %v)",
			len(left), len(apps), strings.Contains(string(left), "func Apps()"), err)
	}
}

// The new entry goes before the first app of the project whose name
// sorts after it, also when the function ends in a switch.
func TestStartAppOrdersAppsInAFunctionThatDoesNotEndInReturn(t *testing.T) {
	root := turnProject(t, `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/books"
)

func Apps() []gdproject.App {
	switch {
	default:
		return []gdproject.App{auth.App, books.New()}
	}
}
`, turnCommands)
	if err := (management.Scaffolder{}).StartApp(root, "authors"); err != nil {
		t.Fatal(err)
	}
	edited, err := os.ReadFile(filepath.Join(root, "internal", "project", "apps.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(edited), "authors.New()") > strings.Index(string(edited), "books.New()") {
		t.Errorf("authors was registered after books:\n%s", edited)
	}
}
