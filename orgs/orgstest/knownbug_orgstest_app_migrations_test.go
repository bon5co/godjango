package orgstest_test

import (
	"io/fs"
	"net/http"
	"os"
	"testing"
	"testing/fstest"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
)

// issue76Books is an ordinary project app: one table, one organization route.
type issue76Books struct{}

func (issue76Books) Name() string { return "books" }

func (issue76Books) MigrationFS() fs.FS {
	return fstest.MapFS{
		"20261221000000_books.up.sql": {Data: []byte(
			"CREATE TABLE books_books (id text PRIMARY KEY, organization_id text NOT NULL, title text NOT NULL);",
		)},
		"20261221000000_books.down.sql": {Data: []byte("DROP TABLE books_books;")},
	}
}

func (issue76Books) OrgRoutes(router chi.Router, services web.RuntimeServices) {
	router.Get("/books/", func(response http.ResponseWriter, request *http.Request) {
		current, _ := orgs.Current(request)
		var count int
		err := services.Database.Bun().NewRaw(
			"SELECT count(*) FROM books_books WHERE organization_id = ?", current.Organization.ID,
		).Scan(request.Context(), &count)
		if err != nil {
			http.Error(response, err.Error(), http.StatusInternalServerError)
			return
		}
		response.WriteHeader(http.StatusOK)
	})
}

// docs/organizations.md, "Testing with orgstest": the kit is "for testing
// organization behaviour, for the framework and for projects", and WithApps
// "adds project apps". An app's tables are part of the app (MigrationFS).
func TestIssue76WithAppsAppliesTheAppsMigrations(t *testing.T) {
	knownbug.Expect(t, 76, "no such table: books_books")
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, append(options, orgstest.WithApps(issue76Books{}))...)
			alice := env.NewUser("alice")
			page := env.LoginAs(alice).Get("/o/alice/books/")
			if page.Status != http.StatusOK {
				t.Fatalf("GET /o/alice/books/ = %d %s, want 200", page.Status, page.Body)
			}
		})
	}
}
