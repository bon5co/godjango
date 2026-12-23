package docs_test

import (
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// docs/database.md: the first snippet opens the database from the project's
// settings. In a generated project DatabaseURL is an env.Secret, whose String
// is "[REDACTED]" (docs/environment.md).
func TestIssue65DatabaseSnippetPassesTheRealDSN(t *testing.T) {
	knownbug.Expect(t, 65, "gives DSN \"[REDACTED]\"")
	block := goSnippet(t, "database.md", "database.DefaultConfig(")
	line, _, _ := strings.Cut(block, "\n")
	out, err := runGo(t, map[string]string{"main.go": `package main

import (
	"fmt"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/env"
)

func main() {
	// RuntimeSettings as startproject generates it.
	settings := struct{ DatabaseURL env.Secret }{"postgres://app:pw@db.example.com/shelf"}
	` + line + `
	fmt.Print(config.DSN)
}
`}, "run", ".")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out != "postgres://app:pw@db.example.com/shelf" {
		t.Errorf("%q gives DSN %q", line, out)
	}
}

// docs/migrations.md "Running": "Construct the catalog from the validated project
// and pair it with the framework database". SQLite is one of the two databases
// startproject offers.
func TestIssue65RunningSnippetMigratesASQLiteProject(t *testing.T) {
	knownbug.Expect(t, 65, "the documented steps fail on SQLite")
	block := goSnippet(t, "migrations.md", "migrations.NewRunner(")
	out, err := runGo(t, map[string]string{"main.go": `package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type settings struct{}

func (settings) Validate() error { return nil }

func run(ctx context.Context) error {
	directory, err := os.MkdirTemp("", "snippet")
	if err != nil {
		return err
	}
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(directory, "db.sqlite")))
	if err != nil {
		return err
	}
	defer db.Close()
	configured, err := project.New(settings{}, auth.App)
	if err != nil {
		return err
	}
` + block + `
	_ = applied
	for _, migration := range status {
		if !migration.Applied {
			return fmt.Errorf("after the snippet %s is still pending, and err = %v (Apply's error was overwritten)", migration.Name, err)
		}
	}
	return err
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
`}, "run", ".")
	if err != nil {
		t.Errorf("the documented steps fail on SQLite: %s", out)
	}
}

// docs/projects.md: the registry snippet together with the document's own
// definition of an app must compile.
func TestIssue65ProjectSnippetsCompileTogether(t *testing.T) {
	knownbug.Expect(t, 65, "the documented registry does not compile")
	registry := goSnippet(t, "projects.md", "project.New(")
	app := goSnippet(t, "projects.md", "type App struct{}")
	out, err := runGo(t, map[string]string{
		"books/books.go":       "package books\n\n" + app + "\n",
		"accounts/accounts.go": "package accounts\n\ntype App struct{}\n\nfunc (App) Name() string { return \"accounts\" }\n",
		"main.go": `package main

import (
	"context"

	"github.com/bon5co/godjango/project"

	"snippet/accounts"
	"snippet/books"
)

type settingsType struct{}

func (settingsType) Validate() error { return nil }

func run(ctx context.Context, settings settingsType) error {
` + registry + `
	return nil
}

func main() { _ = run(context.Background(), settingsType{}) }
`,
	}, "build", "./...")
	if err != nil {
		t.Errorf("the documented registry does not compile:\n%s", out)
	}
}

// docs/organizations.md: the OrgRoutes and orgstest snippets must compile with
// only the surroundings a snippet leaves out (the app type, its model, the
// test function).
func TestIssue65OrganizationSnippetsCompile(t *testing.T) {
	knownbug.Expect(t, 65, "organization snippets do not compile")
	routes := goSnippet(t, "organizations.md", "OrgRoutes(router chi.Router")
	kit := goSnippet(t, "organizations.md", "orgstest.New(")
	out, err := runGo(t, map[string]string{
		"routes/routes.go": `package routes

import (
	"net/http"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

type App struct{}

type Book struct {
	ID string
}

` + routes + "\n",
		"kit/kit_test.go": `package kit_test

import (
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
)

type booksApp struct{}

func (booksApp) Name() string { return "books" }

var roles orgs.RolePermissions

func TestSnippet(t *testing.T) {
` + kit + `
}
`,
	}, "vet", "./...")
	if err != nil {
		t.Errorf("organization snippets do not compile:\n%s", out)
	}
}

// docs/management-cli.md "Project commands": the Commands function must compile
// as an app's commands.go.
func TestIssue65CommandsSnippetCompiles(t *testing.T) {
	knownbug.Expect(t, 65, "the documented commands.go does not compile")
	block := goSnippet(t, "management-cli.md", "func Commands(services")
	out, err := runGo(t, map[string]string{"library/commands.go": `package library

import (
	"context"

	"github.com/bon5co/godjango/management"
)

` + block + "\n"}, "build", "./...")
	if err != nil {
		t.Errorf("the documented commands.go does not compile:\n%s", out)
	}
}
