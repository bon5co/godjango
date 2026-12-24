package management

import (
	"bytes"
	"context"
	"errors"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const genModule = "bookshelf"

// genSkeleton is the part of a project startapp works on, with the registries
// given. An empty string leaves that file out.
func genSkeleton(t *testing.T, apps, commands string) string {
	t.Helper()
	root := t.TempDir()
	for _, directory := range []string{"apps", "internal/project"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(directory)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		ProjectMarker:                  "module=" + genModule + "\n",
		"go.mod":                       "module " + genModule + "\n\ngo 1.26.5\n",
		"internal/project/apps.go":     apps,
		"internal/project/commands.go": commands,
	} {
		if content == "" {
			continue
		}
		genWrite(t, root, name, content)
	}
	return root
}

func genWrite(t *testing.T, root, name, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// genSnapshot is every file and directory below root.
func genSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		content := []byte("directory")
		if !entry.IsDir() {
			if content, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		found[strings.TrimPrefix(path, root)] = string(content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

const genEmptyApps = `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
	}
}
`

const genEmptyCommands = `package project

import (
	"github.com/bon5co/godjango/management"
)

func Commands() []management.Command {
	var registered []management.Command
	return registered
}
`

// The registries as startapp leaves them, for every way they were written:
// by startproject, by the generator of earlier versions, and by hand.
func TestStartAppAddsTheAppAndLeavesTheRestOfTheRegistries(t *testing.T) {
	for _, test := range []struct {
		name                   string
		apps, commands         string
		wantApps, wantCommands string
	}{
		{
			name: "a new project",
			apps: genEmptyApps, commands: genEmptyCommands,
			wantApps: `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
)

func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
		library.New(),
	}
}
`,
			wantCommands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/library"
)

func Commands() []management.Command {
	services := Services()
	var registered []management.Command
	registered = append(registered, library.Commands(services)...)
	return registered
}
`,
		},
		{
			name: "written by an earlier version",
			apps: `package project

import (
	"bookshelf/apps/shop"
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
		shop.New(),
	}
}
`,
			commands: `package project

import (
	"bookshelf/apps/shop"
	"github.com/bon5co/godjango/management"
)

func Commands() []management.Command {
	services := Services()
	var registered []management.Command
	registered = append(registered, shop.Commands(services)...)
	return registered
}
`,
			wantApps: `package project

import (
	"bookshelf/apps/library"
	"bookshelf/apps/shop"
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App,
		library.New(),
		shop.New(),
	}
}
`,
			wantCommands: `package project

import (
	"bookshelf/apps/library"
	"bookshelf/apps/shop"
	"github.com/bon5co/godjango/management"
)

func Commands() []management.Command {
	services := Services()
	var registered []management.Command
	registered = append(registered, library.Commands(services)...)
	registered = append(registered, shop.Commands(services)...)
	return registered
}
`,
		},
		{
			name: "edited by hand, with comments",
			apps: `package project

import (
	"github.com/acme/billing"
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	// the shop
	"bookshelf/apps/shop"
	"bookshelf/apps/zeta"
)

// Apps, by hand.
func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App, // accounts
		billing.App,
		shop.New(), // sells
		// The last one.
		zeta.New(),
	}
}
`,
			commands: `package project

import (
	"bookshelf/apps/shop"
	"bookshelf/apps/zeta"
	"github.com/bon5co/godjango/management"
)

func Commands() []management.Command {
	services := Services()
	var registered []management.Command
	registered = append(registered, shop.Commands(services)...)
	// zeta's come last
	registered = append(registered, zeta.Commands(services)...)
	registered = append(registered, nightly()) // every night
	return registered
}

// nightly reports.
func nightly() management.Command { return management.Command{Name: "nightly"} }
`,
			wantApps: `package project

import (
	"github.com/acme/billing"
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
	// the shop
	"bookshelf/apps/shop"
	"bookshelf/apps/zeta"
)

// Apps, by hand.
func Apps() []gdproject.App {
	return []gdproject.App{
		auth.App, // accounts
		billing.App,
		library.New(),
		shop.New(), // sells
		// The last one.
		zeta.New(),
	}
}
`,
			wantCommands: `package project

import (
	"bookshelf/apps/library"
	"bookshelf/apps/shop"
	"bookshelf/apps/zeta"
	"github.com/bon5co/godjango/management"
)

func Commands() []management.Command {
	services := Services()
	var registered []management.Command
	registered = append(registered, library.Commands(services)...)
	registered = append(registered, shop.Commands(services)...)
	// zeta's come last
	registered = append(registered, zeta.Commands(services)...)
	registered = append(registered, nightly()) // every night
	return registered
}

// nightly reports.
func nightly() management.Command { return management.Command{Name: "nightly"} }
`,
		},
		{
			name: "on one line",
			apps: `package project

import "github.com/bon5co/godjango/auth"
import gdproject "github.com/bon5co/godjango/project"

func Apps() []gdproject.App { return []gdproject.App{auth.App} }
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command { return nil }
`,
			wantApps: `package project

import "github.com/bon5co/godjango/auth"
import gdproject "github.com/bon5co/godjango/project"
import "bookshelf/apps/library"

func Apps() []gdproject.App { return []gdproject.App{auth.App, library.New()} }
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() []management.Command {
	services := Services()
	return library.Commands(services)
}
`,
		},
		{
			name: "a variable",
			apps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/zeta"
)

var installed = []gdproject.App{zeta.New()}

func Apps() []gdproject.App {
	return installed
}
`,
			commands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/zeta"
)

func Commands() []management.Command {
	commands := []management.Command{nightly()}
	commands = append(commands, zeta.Commands(Services())...)
	return commands
}
`,
			wantApps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

var installed = []gdproject.App{library.New(), zeta.New()}

func Apps() []gdproject.App {
	return installed
}
`,
			wantCommands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Commands() []management.Command {
	services := Services()
	commands := []management.Command{nightly()}
	commands = append(commands, library.Commands(services)...)
	commands = append(commands, zeta.Commands(Services())...)
	return commands
}
`,
		},
		{
			name: "a helper call",
			apps: `package project

import gdproject "github.com/bon5co/godjango/project"

func Apps() []gdproject.App {
	return everything()
}
`,
			commands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/zeta"
)

func Commands() []management.Command {
	return append(base(), zeta.Commands(Services())...)
}
`,
			wantApps: `package project

import gdproject "github.com/bon5co/godjango/project"
import "bookshelf/apps/library"

func Apps() []gdproject.App {
	return append(everything(), library.New())
}
`,
			wantCommands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Commands() []management.Command {
	services := Services()
	return append(append(base(), library.Commands(services)...), zeta.Commands(Services())...)
}
`,
		},
		{
			// An app that is only registered under a condition must not take
			// the new one with it.
			name: "a condition",
			apps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	apps := []gdproject.App{}
	if debug() {
		apps = append(apps, zeta.New())
	}
	return apps
}
`,
			commands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/zeta"
)

func Commands() (registered []management.Command) {
	if debug() {
		registered = append(registered, zeta.Commands(Services())...)
		return
	}
	return
}
`,
			wantApps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	apps := []gdproject.App{}
	if debug() {
		apps = append(apps, zeta.New())
	}
	return append(apps, library.New())
}
`,
			wantCommands: `package project

import (
	"github.com/bon5co/godjango/management"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Commands() (registered []management.Command) {
	services := Services()
	if debug() {
		registered = append(registered, zeta.Commands(Services())...)
		return
	}
	registered = append(registered, library.Commands(services)...)
	return
}
`,
		},
		{
			name: "a returned append and a returned literal",
			apps: `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"
)

func Apps() []gdproject.App {
	return append([]gdproject.App{auth.App},
		extra(),
	)
}
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command { // all of them
	return []management.Command{
		nightly(),
	}
}
`,
			wantApps: `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
)

func Apps() []gdproject.App {
	return append([]gdproject.App{auth.App},
		extra(),
		library.New(),
	)
}
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() []management.Command { // all of them
	services := Services()
	return append([]management.Command{
		nightly(),
	}, library.Commands(services)...)
}
`,
		},
		{
			name: "in front of an argument, and a name that is taken",
			apps: `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	return append([]gdproject.App{auth.App}, zeta.New())
}
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command {
	services := nightly()
	return []management.Command{services}
}
`,
			wantApps: `package project

import (
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	return append([]gdproject.App{auth.App}, library.New(), zeta.New())
}
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() []management.Command {
	services := nightly()
	return append([]management.Command{services}, library.Commands(Services())...)
}
`,
		},
		{
			name: "in front of a whole list",
			apps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	return append(base(), zeta.All()...)
}
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command {
	var registered []management.Command
	services := Services()
	registered = append(registered, nightly(services))
	return registered
}
`,
			wantApps: `package project

import (
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/library"
	"bookshelf/apps/zeta"
)

func Apps() []gdproject.App {
	return append(append(base(), library.New()), zeta.All()...)
}
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() []management.Command {
	var registered []management.Command
	services := Services()
	registered = append(registered, nightly(services))
	registered = append(registered, library.Commands(services)...)
	return registered
}
`,
		},
		{
			name: "nothing returned yet",
			apps: `package project

import gdproject "github.com/bon5co/godjango/project"

func Apps() []gdproject.App {
	return nil
}
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() (_ []management.Command) {
	return
}
`,
			wantApps: `package project

import gdproject "github.com/bon5co/godjango/project"
import "bookshelf/apps/library"

func Apps() []gdproject.App {
	return []gdproject.App{library.New()}
}
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() (_ []management.Command) {
	services := Services()
	return library.Commands(services)
}
`,
		},
		{
			name: "a named result and a return in every branch",
			apps: `package project

import gdproject "github.com/bon5co/godjango/project"

func Apps() (installed []gdproject.App) {
	installed = base()
	return
}
`,
			commands: `package project

import "github.com/bon5co/godjango/management"

func Commands() []management.Command {
	if quiet() {
		return nil
	} else {
		return all()
	}
}
`,
			wantApps: `package project

import gdproject "github.com/bon5co/godjango/project"
import "bookshelf/apps/library"

func Apps() (installed []gdproject.App) {
	installed = base()
	installed = append(installed, library.New())
	return
}
`,
			wantCommands: `package project

import "github.com/bon5co/godjango/management"
import "bookshelf/apps/library"

func Commands() []management.Command {
	services := Services()
	if quiet() {
		return library.Commands(services)
	} else {
		return append(all(), library.Commands(services)...)
	}
}
`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := genSkeleton(t, test.apps, test.commands)
			if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
				t.Fatal(err)
			}
			if got := readGenerated(t, root, "internal/project/apps.go"); got != test.wantApps {
				t.Errorf("apps.go:\n%s\nwant:\n%s", got, test.wantApps)
			}
			if got := readGenerated(t, root, "internal/project/commands.go"); got != test.wantCommands {
				t.Errorf("commands.go:\n%s\nwant:\n%s", got, test.wantCommands)
			}
		})
	}
}

func TestStartAppKeepsTheProjectsAppsInOrder(t *testing.T) {
	root := genSkeleton(t,
		strings.Replace(genEmptyApps, "auth.App,\n", "auth.App,\n\t\tbilling.App,\n", 1),
		strings.Replace(genEmptyCommands, "\treturn registered", "\tregistered = append(registered, nightly())\n\treturn registered", 1))
	for _, name := range []string{"mail", "zoo", "blog", "news"} {
		if err := (Scaffolder{}).StartApp(root, name); err != nil {
			t.Fatal(err)
		}
	}
	for file, entries := range map[string][]string{
		"internal/project/apps.go":     {"auth.App,", "billing.App,", "blog.New()", "mail.New()", "news.New()", "zoo.New()"},
		"internal/project/commands.go": {"nightly()", "blog.Commands(", "mail.Commands(", "news.Commands(", "zoo.Commands("},
	} {
		content := readGenerated(t, root, file)
		previous := -1
		for _, entry := range entries {
			position := strings.Index(content, entry)
			if position <= previous {
				t.Errorf("%s: %q is out of order:\n%s", file, entry, content)
			}
			previous = position
		}
	}
}

// Nothing is written when a registry cannot be edited, and the message says
// which line to add.
func TestStartAppLeavesNothingBehindWhenARegistryCannotBeEdited(t *testing.T) {
	broken := "package project\n\nfunc Apps( {\n"
	noFunction := "package project\n\nvar installed = 1\n"
	noReturn := "package project\n\nfunc Apps() []any { panic(1) }\n"
	for _, test := range []struct {
		name           string
		apps, commands string
		file, line     string
	}{
		{"apps.go does not parse", broken, genEmptyCommands, "apps.go", "library.New()"},
		{"commands.go does not parse", genEmptyApps, broken, "commands.go", "library.Commands(Services())..."},
		{"apps.go has no Apps", noFunction, genEmptyCommands, "apps.go", "library.New()"},
		{"commands.go has no Commands", genEmptyApps, noFunction, "commands.go", "library.Commands(Services())..."},
		{"Apps returns nothing", noReturn, genEmptyCommands, "apps.go", "library.New()"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := genSkeleton(t, test.apps, test.commands)
			before := genSnapshot(t, root)
			err := (Scaffolder{}).StartApp(root, "library")
			if err == nil {
				t.Fatal("startapp succeeded")
			}
			var exit *ExitError
			if errors.As(err, &exit) && exit.Code != ExitFailure {
				t.Errorf("exit status %d, want %d", exit.Code, ExitFailure)
			}
			for _, fragment := range []string{test.file, test.line, `"bookshelf/apps/library"`} {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("the message does not name %q: %v", fragment, err)
				}
			}
			if after := genSnapshot(t, root); !reflect.DeepEqual(before, after) {
				t.Errorf("startapp changed the project: %v", after)
			}
		})
	}
}

// A registry that is missing is written, with the apps that are already there.
func TestStartAppWritesAMissingRegistry(t *testing.T) {
	root := genSkeleton(t, "", "")
	genWrite(t, root, ProjectMarker, "module="+genModule+"\norgs=true\n")
	genWrite(t, root, "apps/shop/app.go", "package shop\n")
	if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
		t.Fatal(err)
	}
	for file, entries := range map[string][]string{
		"internal/project/apps.go":     {"auth.App,", "orgs.App,", "library.New(),", "shop.New(),"},
		"internal/project/commands.go": {"orgs.Commands(services)", "library.Commands(services)", "shop.Commands(services)"},
	} {
		content := readGenerated(t, root, file)
		previous := -1
		for _, entry := range entries {
			position := strings.Index(content, entry)
			if position <= previous {
				t.Errorf("%s: %q is missing or out of order:\n%s", file, entry, content)
			}
			previous = position
		}
	}
}

func genRefused(t *testing.T, root, name string) {
	t.Helper()
	before := genSnapshot(t, root)
	err := (Scaffolder{}).StartApp(root, name)
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != ExitUsage {
		t.Errorf("startapp %q = %v, want a refusal with status %d", name, err, ExitUsage)
	}
	if after := genSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("startapp %q was refused and changed the project", name)
	}
}

func TestStartAppRefusesNamesNoAppCanHave(t *testing.T) {
	root := genSkeleton(t, genEmptyApps, genEmptyCommands)
	names := []string{
		"", "Blog", "has-dash", "../escape", "_hidden", "1st", "a.b",
		"main", "init", "internal", "vendor", "testdata", "documentation", "auth", "orgs",
	}
	for keyword := token.BREAK; keyword <= token.VAR; keyword++ {
		names = append(names, keyword.String())
	}
	for _, name := range names {
		genRefused(t, root, name)
	}
}

func TestStartAppRefusesTheNameOfARegisteredApp(t *testing.T) {
	apps := `package project

import (
	"github.com/acme/billing"
	mail "github.com/acme/mailer/v2"
	"github.com/acme/search/v3"
	"github.com/bon5co/godjango/auth"
	gdproject "github.com/bon5co/godjango/project"

	"bookshelf/apps/shop"
)

func Apps() []gdproject.App {
	return []gdproject.App{auth.App, billing.App, mail.New(), search.NewWith(1), shop.New()}
}
`
	root := genSkeleton(t, apps, genEmptyCommands)
	// shop is imported and has no directory: it is registered all the same.
	for _, name := range []string{"billing", "mail", "mailer", "search", "shop"} {
		genRefused(t, root, name)
	}
	// A directory that is there and registered nowhere is not a wrong name. It
	// is left as it is.
	genWrite(t, root, "apps/library/notes.txt", "keep")
	before := genSnapshot(t, root)
	err := (Scaffolder{}).StartApp(root, "library")
	var exit *ExitError
	if err == nil || errors.As(err, &exit) || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("startapp library = %v", err)
	}
	if after := genSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Errorf("startapp changed the project: %v", after)
	}
	// A package the registry imports without listing an app of it is no app.
	if err := (Scaffolder{}).StartApp(root, "gdproject"); err != nil {
		t.Errorf("startapp gdproject = %v", err)
	}
}

func TestStartAppCommandExitStatuses(t *testing.T) {
	root := genSkeleton(t, genEmptyApps, genEmptyCommands)
	for _, test := range []struct {
		name string
		want int
	}{
		{"library", ExitOK},
		{"library", ExitUsage}, // registered by now
		{"auth", ExitUsage},
		{"func", ExitUsage},
		{"Bad", ExitUsage},
	} {
		var output bytes.Buffer
		code := ExecuteProject(context.Background(), []string{"startapp", test.name},
			ProjectOptions{WorkingDirectory: root}, Streams{Out: &output, Err: &output})
		if code != test.want {
			t.Errorf("startapp %s: exit %d, want %d: %s", test.name, code, test.want, output.String())
		}
	}
}

// The names that mean something else in a registry, or in Go, are imported
// under another one, and the project builds with all of them.
func TestStartAppImportsATakenNameAsNAMEapp(t *testing.T) {
	framework, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	root := genSkeleton(t, genEmptyApps, genEmptyCommands)
	sums, err := os.ReadFile(filepath.Join(framework, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	genWrite(t, root, "go.sum", string(sums))
	genWrite(t, root, "go.mod", "module "+genModule+"\n\ngo 1.26.5\n\nrequire github.com/bon5co/godjango v0.0.0\n\nreplace github.com/bon5co/godjango => "+filepath.ToSlash(framework)+"\n")
	// Services is what startproject writes; the others are declarations a
	// project may have made itself.
	genWrite(t, root, "internal/project/services.go", `package project

import "github.com/bon5co/godjango/management"

func Services() management.ProjectServices { return management.ProjectServices{} }

func routes() {}

var (
	routesapp, billing = 1, 2
)

type settings struct{}

const home = 3
`)

	// routes is a function and routesapp a variable, so the app routes is
	// imported as routesapp2, a name the app of that name then cannot have.
	taken := []string{"services", "registered", "management", "gdproject", "routes", "billing", "settings", "home"}
	taken = append(taken, "auth_", "routesapp2")
	free := []string{"app", "apps", "build", "c", "chi", "cmd", "context", "database", "embed", "env", "fs", "net", "project", "unsafe", "view", "web", "x_test", "linux", "amd64"}
	var predeclared []string
	for _, name := range types.Universe.Names() {
		predeclared = append(predeclared, name)
	}
	for _, name := range append(append(append([]string{}, taken...), predeclared...), free...) {
		if err := (Scaffolder{}).StartApp(root, name); err != nil {
			t.Fatalf("startapp %s: %v", name, err)
		}
	}

	apps := readGenerated(t, root, "internal/project/apps.go")
	commands := readGenerated(t, root, "internal/project/commands.go")
	imported := func(file, alias, name string) bool {
		line := `"` + genModule + "/apps/" + name + `"`
		if alias != name {
			line = alias + " " + line
		}
		return strings.Contains(file, "\t"+line+"\n")
	}
	for _, test := range []struct{ name, inApps, inCommands string }{
		{"append", "appendapp", "appendapp"},
		{"string", "stringapp", "stringapp"},
		{"new", "newapp", "newapp"},
		{"billing", "billingapp", "billingapp"},
		{"routes", "routesapp2", "routesapp2"},
		// the name the app routes is imported under by now
		{"routesapp2", "routesapp2app", "routesapp2app"},
		{"management", "management", "managementapp"},
		{"gdproject", "gdprojectapp", "gdproject"},
		{"services", "services", "servicesapp"},
		{"registered", "registered", "registeredapp"},
		{"web", "web", "web"},
	} {
		if !imported(apps, test.inApps, test.name) {
			t.Errorf("apps.go does not import %s as %s:\n%s", test.name, test.inApps, apps)
		}
		if !imported(commands, test.inCommands, test.name) {
			t.Errorf("commands.go does not import %s as %s:\n%s", test.name, test.inCommands, commands)
		}
	}
	runGo(t, root, "mod", "tidy")
	runGo(t, root, "build", "./...")
	runGo(t, root, "vet", "./...")
}
