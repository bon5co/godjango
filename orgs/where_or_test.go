package orgs_test

import (
	"context"
	"os"
	"testing"

	"github.com/bon5co/godjango/orgs"
	"github.com/bon5co/godjango/orgs/orgstest"
	"github.com/uptrace/bun"
)

type whereOrBook struct {
	bun.BaseModel `bun:"table:where_or_books,alias:book"`

	ID             string `bun:"id,pk"`
	OrganizationID string `bun:"organization_id"`
	Title          string `bun:"title"`
	Author         string `bun:"author"`
}

// orgs.Where: "Where scopes a query to one organization ... so a handler cannot
// forget the filter". A search over two columns written with bun's WhereOr is
// the ordinary way to reach it.
func TestWhereStillScopesAQueryThatUsesWhereOr(t *testing.T) {
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, options...)
			ctx := context.Background()
			db := env.DB.Bun()
			if _, err := db.NewCreateTable().Model((*whereOrBook)(nil)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			mine := orgs.Organization{ID: "mine"}
			books := []whereOrBook{
				{ID: "1", OrganizationID: "mine", Title: "go", Author: "ann"},
				{ID: "2", OrganizationID: "theirs", Title: "go", Author: "zed"},
			}
			if _, err := db.NewInsert().Model(&books).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var found []whereOrBook
			query := db.NewSelect().Model(&found).
				Where("title = ?", "go").
				WhereOr("author = ?", "go").
				ApplyQueryBuilder(orgs.Where(mine))
			t.Log(query.String())
			if err := query.Scan(ctx); err != nil {
				t.Fatal(err)
			}
			for _, book := range found {
				if book.OrganizationID != "mine" {
					t.Fatalf("a query scoped to %q returned book %s of organization %q", mine.ID, book.ID, book.OrganizationID)
				}
			}
		})
	}
}
