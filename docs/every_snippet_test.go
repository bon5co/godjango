package docs_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// docBlock is one Go block of a document.
type docBlock struct {
	document string
	line     int
	code     string
	fragment bool
}

// docGoBlocks returns every Go block of the README and the documents. A block
// that is no statement or declaration of its own is opened with "go fragment".
func docGoBlocks(t *testing.T) []docBlock {
	t.Helper()
	documents, err := filepath.Glob("*.md")
	if err != nil {
		t.Fatal(err)
	}
	var blocks []docBlock
	for _, document := range append(documents, "../README.md") {
		var current *docBlock
		for number, line := range strings.Split(docRead(t, document), "\n") {
			fence := strings.TrimSpace(line)
			switch {
			case current != nil && fence == "```":
				blocks = append(blocks, *current)
				current = nil
			case current != nil:
				current.code += line + "\n"
			case fence == "```go" || fence == "```go fragment":
				current = &docBlock{document: document, line: number + 1, fragment: fence != "```go"}
			case strings.HasPrefix(fence, "```go ") || strings.HasPrefix(fence, "```golang") || strings.HasPrefix(fence, "```Go"):
				t.Errorf("%s:%d: a Go block is opened with \"go\" or \"go fragment\", not %q", document, number+1, fence)
			}
		}
		if current != nil {
			t.Errorf("%s:%d: the Go block is not closed", document, current.line)
		}
	}
	return blocks
}

// docSnippet says what surrounds one Go block: what the block itself leaves out
// and nothing more, so that a name it should declare or use still fails.
type docSnippet struct {
	document string
	marker   string // only one block of the document holds it
	// files gets the block and returns the files of a directory of its own, in
	// a module named "snippet".
	files func(directory, block string) map[string]string
}

// docImports writes an import declaration. A name with a space is "alias path".
func docImports(paths ...string) string {
	if len(paths) == 0 {
		return ""
	}
	out := "import (\n"
	for _, path := range paths {
		alias, name, found := strings.Cut(path, " ")
		if !found {
			alias, name = "", path
		}
		out += fmt.Sprintf("\t%s %q\n", alias, name)
	}
	return out + ")\n\n"
}

// docDeclarations puts a block of declarations into a package, with the
// declarations around it.
func docDeclarations(around string, imports ...string) func(string, string) map[string]string {
	return func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports(imports...) + around + "\n\n" + block}
	}
}

// docStatements puts a block of statements into a function that returns an
// error. after holds what follows it.
func docStatements(around, parameters, after string, imports ...string) func(string, string) map[string]string {
	return func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports(imports...) + around +
			"\n\nfunc snippet(" + parameters + ") error {\n" + block + after + "\n}\n"}
	}
}

const (
	docAuth       = "github.com/bon5co/godjango/auth"
	docBun        = "github.com/uptrace/bun"
	docChi        = "github.com/go-chi/chi/v5"
	docDatabase   = "github.com/bon5co/godjango/database"
	docEnv        = "github.com/bon5co/godjango/env"
	docManagement = "github.com/bon5co/godjango/management"
	docMigrations = "github.com/bon5co/godjango/migrations"
	docOrgs       = "github.com/bon5co/godjango/orgs"
	docProject    = "github.com/bon5co/godjango/project"
	docTempl      = "github.com/a-h/templ"
	docView       = "github.com/bon5co/godjango/web/view"
	docWeb        = "github.com/bon5co/godjango/web"
)

// docPages stands for the components of a project.
const docPages = `type pages struct{}

func (pages) List([]string) templ.Component { return nil }
func (pages) Page([]string) templ.Component { return nil }

var books, shelf pages`

const docViewParameters = "response http.ResponseWriter, request *http.Request, items, rows []string, " +
	"settings struct {\nSiteOrigin string\nDebug bool\n}"

func docViewSnippet(after string, imports ...string) func(string, string) map[string]string {
	return docStatements(docPages, docViewParameters, after, append([]string{"net/http", docTempl}, imports...)...)
}

const docBook = `type Book struct {
	bun.BaseModel
	ID             string
	Title          string
	Author         string
	OrganizationID string
}`

var docScopedDelete = docStatements(docBook,
	"ctx context.Context, db *bun.DB, current orgs.Context, title, author string",
	"return err", "context", docOrgs, docBun)

// docProjectFiles stand for the files startproject writes beside the site.
const docProjectFiles = `package project

import (
	"github.com/bon5co/godjango/env"
	gdproject "github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
)

type RuntimeSettings struct {
	DatabaseURL   env.Secret
	SessionSecret env.Secret
	Port          int
}

func LoadRuntimeSettings() (RuntimeSettings, error)                   { return RuntimeSettings{}, nil }
func Configure() (*gdproject.Project, error)                          { return nil, nil }
func SessionSettings(RuntimeSettings) web.SessionConfig               { return web.SessionConfig{} }
func CSRFSettings(RuntimeSettings) web.CSRFConfig                     { return web.CSRFConfig{} }
func StatelessPaths() web.StatelessPaths                              { return nil }
func Middleware(RuntimeSettings, web.SiteServices) []web.Middleware   { return nil }
`

var docSnippets = []docSnippet{
	{"auth-persistence.md", "auth.NewManager(", docStatements("", "db *database.DB",
		"_, _ = store, manager\nreturn nil", docAuth, docDatabase)},
	{"auth-persistence.md", "store.CreateGroup(", docStatements("",
		"ctx context.Context, store *auth.BunStore, user *auth.User", "return nil", "context", docAuth)},
	{"auth-persistence.md", "store.RunInTx(", docStatements("",
		"ctx context.Context, store *auth.BunStore, user *auth.User", "return err", "context", docAuth)},

	{"database.md", "database.DefaultConfig(", docStatements("",
		"ctx context.Context, settings struct{ DatabaseURL env.Secret }", "return nil",
		"context", docDatabase, docEnv)},
	{"database.md", "database.RunInTx(", docStatements("", "ctx context.Context, db *database.DB",
		"return err", "context", docDatabase, docBun)},

	{"environment.md", "env.New(", docStatements("", "", "return nil", "net/url", docEnv)},
	{"environment.md", "env.WithoutDotEnv()", docStatements("", "schema *env.Schema", "return err", docEnv)},

	{"README.md", "package books", func(_, block string) map[string]string {
		return map[string]string{"app.go": "package books\n\ntype App struct{}\n", "routes.go": block}
	}},

	{"http-runtime.md", "func StatelessPaths()", docDeclarations("", docWeb)},
	{"http-runtime.md", "type PersistentSessionStore interface", docDeclarations(
		// The listing is the interface of the package, both ways round.
		"var (\n_ web.PersistentSessionStore = PersistentSessionStore(nil)\n"+
			"_ PersistentSessionStore = web.PersistentSessionStore(nil)\n)",
		"context", "time", docAuth, docWeb)},
	{"http-runtime.md", "func RequestBodyLimits()", docDeclarations("const MaxRequestBody = 1 << 20", docWeb)},
	{"http-runtime.md", "RequestBodyLimits().Middleware(),", func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports(docWeb) +
			"func RequestBodyLimits() web.BodyLimits { return web.BodyLimits{} }\n\n" +
			"var _ = []web.Middleware{\n" + block + "}\n"}
	}},
	{"http-runtime.md", "Reject: func(", func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports("net/http", docWeb) +
			"var _ = web.BodyLimits{\n" + block + "}\n"}
	}},

	{"management-cli.md", "func Commands(services", docDeclarations("", "context", docManagement)},

	{"migrations.md", "MigrationFS()", func(_, block string) map[string]string {
		return map[string]string{
			"p.go":                 "package p\n\n" + docImports("embed", "io/fs") + "type App struct{}\n\n" + block,
			"migrations/first.sql": "SELECT 1;\n",
		}
	}},
	{"migrations.md", "migrations.Scaffolder{}", docStatements("", "directory string",
		"_ = files\nreturn err", docMigrations)},
	{"migrations.md", "migrations.NewRunner(", docStatements("",
		"ctx context.Context, configured *project.Project, db *database.DB",
		"_, _ = applied, status\nreturn err", "context", docDatabase, docMigrations, docProject)},
	{"migrations.md", "runner.Rollback(", docStatements("",
		"ctx context.Context, runner *migrations.Runner", "_ = rolledBack\nreturn err", "context", docMigrations)},

	{"organizations.md", "func OrganizationRoles()", docDeclarations("", docAuth, docOrgs)},
	{"organizations.md", "OrgRoutes(router chi.Router", docDeclarations(
		"type App struct{}\n\ntype Book struct{ ID string }", "net/http", docOrgs, docWeb, docChi)},
	{"organizations.md", "orgs.WhereGroup(", docScopedDelete},
	{"organizations.md", "orgstest.New(", func(_, block string) map[string]string {
		return map[string]string{"p_test.go": "package p\n\n" +
			docImports("testing", docOrgs, "github.com/bon5co/godjango/orgs/orgstest") +
			"type booksApp struct{}\n\nfunc (booksApp) Name() string { return \"books\" }\n\n" +
			"var roles orgs.RolePermissions\n\nfunc TestSnippet(t *testing.T) {\n" + block + "}\n"}
	}},

	{"projects.md", "project.New(", func(directory, block string) map[string]string {
		app := "\n\ntype App struct{}\n\nfunc (App) Name() string { return %q }\n"
		return map[string]string{
			"books/books.go":       "package books" + fmt.Sprintf(app, "books"),
			"accounts/accounts.go": "package accounts" + fmt.Sprintf(app, "accounts"),
			"p.go": "package p\n\n" + docImports("context", docProject,
				"snippet/"+directory+"/accounts", "snippet/"+directory+"/books") +
				"type settingsType struct{}\n\nfunc (settingsType) Validate() error { return nil }\n\n" +
				"func snippet(ctx context.Context, settings settingsType) error {\n" + block + "return nil\n}\n",
		}
	}},
	{"projects.md", "SecretKey   env.Secret", docDeclarations("", "errors", docEnv)},
	{"projects.md", "type App struct{}", docDeclarations("")},

	{"upgrading.md", "strings.IndexByte(title, 0)", func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports("net/http", "strings", docWeb) +
			"func snippet(response http.ResponseWriter, request *http.Request, title string) {\n" + block + "}\n"}
	}},
	{"upgrading.md", "web.NewAuthHandlers(", docStatements("",
		"manager *auth.Manager, sessionSecret, resetSecret []byte, "+
			"sendReset func(context.Context, web.ResetMessage) error",
		"_ = authHandlers\nreturn err", "context", "time", docAuth, docWeb)},
	{"upgrading.md", "func (backend Backend) RecordLogin", docDeclarations(
		"type Backend struct{ manager *auth.Manager }", "context", docAuth)},
	{"upgrading.md", "login := func(", docStatements("", "manager *auth.Manager, sessionSecret []byte",
		"_ = login\nreturn nil", "net/http", docAuth, docWeb)},
	{"upgrading.md", "type SealedStore", docDeclarations(
		"func seal(data []byte) []byte { return data }\n\nvar _ web.PersistentSessionStore = SealedStore{}",
		"context", docAuth, docWeb)},
	{"upgrading.md", "view.WantsFragment(", docStatements(docPages, "request *http.Request, items []string",
		"_ = content\nreturn nil", "net/http", docTempl, docView)},
	{"upgrading.md", "view.AssetURL(", docStatements("", "", "_, _ = stylesheet, script\nreturn nil", docView)},
	{"upgrading.md", "web.Main(", func(directory, block string) map[string]string {
		return map[string]string{"main.go": strings.Replace(block,
			`"bookshelf/internal/project"`, `"snippet/`+directory+`/internal/project"`, 1)}
	}},
	{"upgrading.md", "func Site()", nil}, // built with the main that runs it, below
	{"upgrading.md", `env.Optional("PORT"`, func(_, block string) map[string]string {
		return map[string]string{"p.go": "package p\n\n" + docImports(docEnv) +
			"var settings struct{ Port int }\n\nvar _ = []env.Declaration{\n" + block + "}\n"}
	}},
	{"upgrading.md", "management.RunDevelopmentServer(", docStatements(
		"func LoadRuntimeSettings() (struct{ Port int }, error) { return struct{ Port int }{}, nil }",
		"", "_ = runServer\nreturn nil", "context", docManagement)},
	{"upgrading.md", "management.SettingsDirectory()", docStatements("", "", "_ = directory\nreturn err", docManagement)},
	{"upgrading.md", "orgs.NewHandlers(", docStatements(
		"func OrganizationRoles() orgs.RolePermissions { return orgs.RolePermissions{} }",
		"configured *project.Project", "_ = routes\nreturn nil",
		"context", "log/slog", docOrgs, docProject, docWeb, docChi)},
	{"upgrading.md", "management.ExitError{", docStatements("", "", "return failure", "errors", docManagement)},
	{"upgrading.md", ".Count(ctx)", docStatements("", "ctx context.Context, db *bun.DB",
		"var count int64 = total\n_, _ = count, query\nreturn err", "context", docBun)},
	{"upgrading.md", "orgs.Commands(Services())", docStatements(
		"func Services() management.ProjectServices { return management.ProjectServices{} }",
		"registered []management.Command", "_ = registered\nreturn nil", docManagement, docOrgs)},
	{"upgrading.md", "orgs.WhereGroup(", docScopedDelete},

	{"views.md", "view.NoStore", docViewSnippet("return err", docView, docWeb)},
	{"views.md", `view.AssetURL("godjango.css")`, docViewSnippet("_ = stylesheet\nreturn nil", docView)},
	{"views.md", "Stylesheets: []string", docViewSnippet("return err", docView)},
	{"views.md", "Scripts: []string", docViewSnippet("return err", docView)},
	{"views.md", "view.Meta{", docViewSnippet("return err", docView)},
	{"views.md", "web.SecurityHeaders(", docViewSnippet("return nil", docWeb)},
}

// Every Go block of the documentation compiles with this checkout, inside the
// surroundings it leaves out.
func TestEveryGoSnippetCompiles(t *testing.T) {
	files := map[string]string{}
	used := make([]bool, len(docSnippets))
	names := []string{}
	var site, siteRoot string
	for _, block := range docGoBlocks(t) {
		document := filepath.Base(block.document)
		var matching []int
		for index, snippet := range docSnippets {
			if snippet.document == document && strings.Contains(block.code, snippet.marker) {
				matching = append(matching, index)
			}
		}
		if len(matching) != 1 {
			t.Errorf("%s:%d: %d entries of docSnippets surround this Go block, want one",
				block.document, block.line, len(matching))
			continue
		}
		index := matching[0]
		if used[index] {
			t.Errorf("%s:%d: a second block holds %q", block.document, block.line, docSnippets[index].marker)
			continue
		}
		used[index] = true
		if docSnippets[index].files == nil {
			site = block.code
			continue
		}
		directory := fmt.Sprintf("s%02d", index)
		names = append(names, fmt.Sprintf("snippet/%s is %s:%d", directory, block.document, block.line))
		if docSnippets[index].marker == "web.Main(" {
			siteRoot = directory
		}
		for name, content := range docSnippets[index].files(directory, block.code) {
			files[directory+"/"+name] = content
		}
	}
	for index, snippet := range docSnippets {
		if !used[index] {
			t.Errorf("%s: no Go block holds %q any more", snippet.document, snippet.marker)
		}
	}
	files[siteRoot+"/internal/project/site.go"] = site
	files[siteRoot+"/internal/project/settings.go"] = docProjectFiles
	out, err := runGo(t, files, "vet", "./...")
	if err != nil {
		t.Errorf("documented Go does not compile:\n%s\n%s", out, strings.Join(names, "\n"))
	}
}

// A block that cannot stand as statements or declarations says so.
func TestFragmentsAreMarked(t *testing.T) {
	fragments := map[string]bool{
		"RequestBodyLimits().Middleware(),": true,
		"Reject: func(":                     true,
		`env.Optional("PORT"`:               true,
	}
	for _, block := range docGoBlocks(t) {
		marked := false
		for marker := range fragments {
			marked = marked || strings.HasPrefix(strings.TrimSpace(block.code), marker)
		}
		if marked != block.fragment {
			t.Errorf("%s:%d: marked as a fragment is %v, want %v", block.document, block.line, block.fragment, marked)
		}
	}
}
