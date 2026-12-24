package orgs_test

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/orgs"
	"github.com/uptrace/bun"
)

type keepAuthor struct {
	bun.BaseModel `bun:"table:keep_authors,alias:author"`

	ID             string `bun:"id,pk"`
	OrganizationID string `bun:"organization_id"`
	Name           string `bun:"name"`
}

type keepNote struct {
	bun.BaseModel `bun:"table:keep_notes,alias:note"`

	ID             string `bun:"id,pk"`
	BookID         string `bun:"book_id"`
	OrganizationID string `bun:"organization_id"`
}

type keepBook struct {
	bun.BaseModel `bun:"table:keep_books,alias:book"`

	ID             string      `bun:"id,pk"`
	OrganizationID string      `bun:"organization_id"`
	Title          string      `bun:"title"`
	AuthorID       string      `bun:"author_id"`
	Author         *keepAuthor `bun:"rel:belongs-to,join:author_id=id"`
	Notes          []*keepNote `bun:"rel:has-many,join:id=book_id"`
	DeletedAt      time.Time   `bun:"deleted_at,soft_delete,nullzero"`
}

// keepShelf is read from a view that leaves hidden rows out.
type keepShelf struct {
	bun.BaseModel `bun:"table:keep_shelves,alias:shelf,select:keep_open_shelves"`

	ID             string `bun:"id,pk"`
	OrganizationID string `bun:"organization_id"`
	Hidden         bool   `bun:"hidden"`
}

var (
	keepMine   = orgs.Organization{ID: "mine"}
	keepTheirs = orgs.Organization{ID: "theirs"}
)

func keepEachDatabase(t *testing.T, run func(t *testing.T, db *database.DB)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { run(t, testdb.SQLite(t)) })
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		t.Run("postgres", func(t *testing.T) { run(t, testdb.Postgres(t)) })
	}
}

// keepShelve fills the tables: books 1 to 3 are mine, 3 soft-deleted; books 4
// and 5 are theirs, with the titles and authors of mine.
func keepShelve(t *testing.T, db *bun.DB) {
	t.Helper()
	ctx := context.Background()
	// The view goes first. Bun would drop the view name of keepShelf, so the
	// tables are named here.
	for _, statement := range []string{
		"DROP VIEW IF EXISTS keep_open_shelves",
		"DROP TABLE IF EXISTS keep_shelves",
		"DROP TABLE IF EXISTS keep_authors",
		"DROP TABLE IF EXISTS keep_notes",
		"DROP TABLE IF EXISTS keep_books",
	} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, model := range []any{(*keepAuthor)(nil), (*keepNote)(nil), (*keepBook)(nil), (*keepShelf)(nil)} {
		if _, err := db.NewCreateTable().Model(model).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx,
		"CREATE VIEW keep_open_shelves AS SELECT * FROM keep_shelves WHERE NOT hidden"); err != nil {
		t.Fatal(err)
	}
	for _, rows := range []any{
		&[]keepAuthor{{ID: "a1", OrganizationID: "mine", Name: "ann"}, {ID: "a2", OrganizationID: "theirs", Name: "zed"}},
		&[]keepNote{
			{ID: "n1", BookID: "1", OrganizationID: "mine"},
			{ID: "n2", BookID: "1", OrganizationID: "theirs"},
			{ID: "n3", BookID: "4", OrganizationID: "theirs"},
		},
		&[]keepBook{
			{ID: "1", OrganizationID: "mine", Title: "go", AuthorID: "a1"},
			{ID: "2", OrganizationID: "mine", Title: "rust", AuthorID: "a1"},
			{ID: "3", OrganizationID: "mine", Title: "go", AuthorID: "a1", DeletedAt: time.Now()},
			{ID: "4", OrganizationID: "theirs", Title: "go", AuthorID: "a1"},
			{ID: "5", OrganizationID: "theirs", Title: "rust", AuthorID: "a2"},
		},
		&[]keepShelf{
			{ID: "s1", OrganizationID: "mine"},
			{ID: "s2", OrganizationID: "mine", Hidden: true},
			{ID: "s3", OrganizationID: "theirs"},
		},
	} {
		if _, err := db.NewInsert().Model(rows).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func keepIDs(books []keepBook) string {
	ids := make([]string, 0, len(books))
	for _, book := range books {
		ids = append(ids, book.ID)
	}
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

func TestScopedSelectReturnsOnlyRowsOfTheOrganization(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		ctx := context.Background()
		db := database.Bun()
		keepShelve(t, db)
		where := orgs.Where(keepMine)
		search := func(q bun.QueryBuilder) bun.QueryBuilder {
			return q.Where("book.title = ?", "go").WhereOr("book.title = ?", "rust")
		}
		for name, test := range map[string]struct {
			query func(found *[]keepBook) *bun.SelectQuery
			want  string
		}{
			"alone": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where)
			}, "1,2"},
			"WhereOr before": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).Where("title = ?", "go").WhereOr("title = ?", "rust").ApplyQueryBuilder(where)
			}, "1,2"},
			"WhereOr after": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).Where("title = ?", "go").WhereOr("title = ?", "rust")
			}, "1,2"},
			"WhereOr alone after": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).WhereOr("1 = 1")
			}, "1,2"},
			"OR group after": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).
					WhereGroup(" OR ", func(q *bun.SelectQuery) *bun.SelectQuery { return q.Where("1 = 1") })
			}, "1,2"},
			"model after": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().ApplyQueryBuilder(where).WhereOr("1 = 1").Model(found)
			}, "1,2"},
			"applied twice": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).ApplyQueryBuilder(where)
			}, "1,2"},
			"for two organizations": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).ApplyQueryBuilder(orgs.Where(keepTheirs))
			}, ""},
			"WhereGroup": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(orgs.WhereGroup(keepMine, search))
			}, "1,2"},
			"WhereGroup then WhereOr": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(orgs.WhereGroup(keepMine, search)).WhereOr("1 = 1")
			}, "1,2"},
			"WhereGroup that adds nothing": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(orgs.WhereGroup(keepMine,
					func(q bun.QueryBuilder) bun.QueryBuilder { return q }))
			}, "1,2"},
			"join": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).
					Join("JOIN keep_authors AS a ON a.id = book.author_id").
					ApplyQueryBuilder(where).WhereOr("a.name = ?", "ann")
			}, "1,2"},
			"belongs-to relation": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).Relation("Author").ApplyQueryBuilder(where).WhereOr("author.name = ?", "ann")
			}, "1,2"},
			"WherePK of a slice": {func(found *[]keepBook) *bun.SelectQuery {
				*found = []keepBook{{ID: "1"}, {ID: "4"}, {ID: "5"}}
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).WherePK()
			}, "1"},
			"with soft-deleted rows": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).WhereAllWithDeleted().WhereOr("1 = 1")
			}, "1,2,3"},
			"soft-deleted rows only": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).WhereDeleted().WhereOr("1 = 1")
			}, "3"},
			"ordered and limited": {func(found *[]keepBook) *bun.SelectQuery {
				return db.NewSelect().Model(found).ApplyQueryBuilder(where).WhereOr("1 = 1").Order("book.id DESC").Limit(10)
			}, "1,2"},
		} {
			t.Run(name, func(t *testing.T) {
				var found []keepBook
				query := test.query(&found)
				_ = query.String() // writing a query out leaves it as it was
				if err := query.Scan(ctx); err != nil {
					t.Fatal(err)
				}
				if got := keepIDs(found); got != test.want {
					t.Errorf("found %q, want %q: %s", got, test.want, query)
				}
			})
		}
	})
}

func TestScopedSelectCountsAndChecksExistenceInTheOrganization(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		ctx := context.Background()
		db := database.Bun()
		keepShelve(t, db)
		scoped := func(model any) *bun.SelectQuery {
			return db.NewSelect().Model(model).Where("title = ?", "go").WhereOr("title = ?", "rust").
				ApplyQueryBuilder(orgs.Where(keepMine))
		}

		count, err := scoped((*keepBook)(nil)).Count(ctx)
		if err != nil || count != 2 {
			t.Errorf("Count = %d, %v; want 2", count, err)
		}
		grouped, err := scoped((*keepBook)(nil)).Column("title").Group("title").Count(ctx)
		if err != nil || grouped != 2 {
			t.Errorf("Count of groups = %d, %v; want 2", grouped, err)
		}
		var page []keepBook
		total, err := scoped(&page).Order("book.id").Limit(1).ScanAndCount(ctx)
		if err != nil || total != 2 || keepIDs(page) != "1" {
			t.Errorf("ScanAndCount = %d, %q, %v; want 2 and book 1", total, keepIDs(page), err)
		}
		var all []keepBook
		total, err = scoped(&all).ScanAndCount(ctx)
		if err != nil || total != 2 || keepIDs(all) != "1,2" {
			t.Errorf("ScanAndCount without a limit = %d, %q, %v", total, keepIDs(all), err)
		}
		for id, want := range map[string]bool{"1": true, "4": false, "5": false} {
			exists, err := db.NewSelect().Model((*keepBook)(nil)).ApplyQueryBuilder(orgs.Where(keepMine)).
				Where("book.id = ?", id).Exists(ctx)
			if err != nil || exists != want {
				t.Errorf("Exists(%s) = %v, %v; want %v", id, exists, err, want)
			}
		}
		one := &keepBook{ID: "4"}
		if err := db.NewSelect().Model(one).ApplyQueryBuilder(orgs.Where(keepMine)).WherePK().Scan(ctx); err == nil {
			t.Errorf("WherePK read the book of another organization: %+v", one)
		}
		var titles []string
		if err := scoped((*keepBook)(nil)).Column("title").Order("title").Scan(ctx, &titles); err != nil ||
			strings.Join(titles, ",") != "go,rust" {
			t.Errorf("titles = %v, %v", titles, err)
		}
		var inside []string
		if err := db.NewSelect().TableExpr("(?) AS found", scoped((*keepBook)(nil))).Column("found.id").
			Order("found.id").Scan(ctx, &inside); err != nil || strings.Join(inside, ",") != "1,2" {
			t.Errorf("as a subquery = %v, %v", inside, err)
		}
	})
}

func TestScopedRelationOfManyKeepsToTheOrganization(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		db := database.Bun()
		keepShelve(t, db)
		var found []keepBook
		if err := db.NewSelect().Model(&found).
			Relation("Notes", func(q *bun.SelectQuery) *bun.SelectQuery {
				return q.ApplyQueryBuilder(orgs.Where(keepMine)).WhereOr("1 = 1")
			}).
			ApplyQueryBuilder(orgs.Where(keepMine)).Order("book.id").
			Scan(context.Background()); err != nil {
			t.Fatal(err)
		}
		if keepIDs(found) != "1,2" || len(found[0].Notes) != 1 || found[0].Notes[0].ID != "n1" {
			t.Fatalf("found %q with notes %+v, want books 1,2 and note n1 alone", keepIDs(found), found[0].Notes)
		}
	})
}

func TestScopedSelectReadsTheViewOfASelectTag(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		db := database.Bun()
		keepShelve(t, db)
		var found []keepShelf
		query := db.NewSelect().Model(&found).ApplyQueryBuilder(orgs.Where(keepMine)).WhereOr("1 = 1")
		if err := query.Scan(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(found) != 1 || found[0].ID != "s1" {
			t.Fatalf("found %+v, want the shelf the view shows of this organization: %s", found, query)
		}
	})
}

func TestScopedSelectRefusesASourceItCannotScope(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		ctx := context.Background()
		db := database.Bun()
		keepShelve(t, db)
		var found []keepBook
		for name, query := range map[string]*bun.SelectQuery{
			"expression": db.NewSelect().Model(&found).ModelTableExpr("keep_books AS book"),
			"expression with arguments": db.NewSelect().Model(&found).
				ModelTableExpr("? AS book", bun.Ident("keep_books")),
			"empty expression":        db.NewSelect().Model(&found).ModelTableExpr(""),
			"expression before model": db.NewSelect().ModelTableExpr("keep_books AS book").Model(&found),
		} {
			err := query.ApplyQueryBuilder(orgs.Where(keepMine)).Scan(ctx)
			if err == nil || !strings.Contains(err.Error(), "ModelTableExpr") {
				t.Errorf("%s: err = %v, want a refusal naming ModelTableExpr", name, err)
			}
		}
		err := db.NewSelect().TableExpr("keep_books AS book").ApplyQueryBuilder(orgs.Where(keepMine)).
			Scan(ctx, &found)
		if err == nil || len(found) != 0 {
			t.Errorf("a select without a model: err = %v, found %q; want a failure and no rows", err, keepIDs(found))
		}
	})
}

func TestScopedSelectForUpdateLocksTheRowsItReturns(t *testing.T) {
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") == "" {
		t.Skip("GODJANGO_TEST_DATABASE_URL is not set, and SQLite has no FOR UPDATE")
	}
	ctx := context.Background()
	db := testdb.Postgres(t).Bun()
	keepShelve(t, db)
	for _, clause := range []string{"UPDATE", "UPDATE OF ?TableAlias"} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		// A failed check must not leave the transaction open: closing the pool
		// waits for it.
		defer func() { _ = tx.Rollback() }()
		// The second condition names a book of another organization.
		var found []keepBook
		if err := tx.NewSelect().Model(&found).Where("book.id = ?", "4").WhereOr("book.id = ?", "1").
			ApplyQueryBuilder(orgs.Where(keepMine)).For(clause).Scan(ctx); err != nil {
			t.Fatal(err)
		}
		if keepIDs(found) != "1" {
			t.Fatalf("FOR %s found %q", clause, keepIDs(found))
		}
		for id, locked := range map[string]bool{"1": true, "2": false, "4": false} {
			_, err := db.ExecContext(ctx, "SELECT 1 FROM keep_books WHERE id = ? FOR UPDATE NOWAIT", id)
			if (err != nil) != locked {
				t.Errorf("FOR %s: book %s locked = %v (%v), want %v", clause, id, err != nil, err, locked)
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
}

// keepLeft is what a write left: every book as id:title, soft-deleted ones
// marked with a dash.
func keepLeft(t *testing.T, db *bun.DB) string {
	t.Helper()
	var books []keepBook
	if err := db.NewSelect().Model(&books).WhereAllWithDeleted().Order("book.id").Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	left := make([]string, 0, len(books))
	for _, book := range books {
		entry := book.ID + ":" + book.Title
		if !book.DeletedAt.IsZero() {
			entry = "-" + entry
		}
		left = append(left, entry)
	}
	return strings.Join(left, " ")
}

const keepUntouched = "1:go 2:rust -3:go 4:go 5:rust"

func TestScopedUpdateAndDeleteTouchOnlyTheOrganization(t *testing.T) {
	keepEachDatabase(t, func(t *testing.T, database *database.DB) {
		ctx := context.Background()
		db := database.Bun()
		either := func(q bun.QueryBuilder) bun.QueryBuilder {
			return q.Where("title = ?", "go").WhereOr("title = ?", "rust")
		}
		nested := func(q bun.QueryBuilder) bun.QueryBuilder {
			return q.Where("title = ?", "nothing").WhereGroup(" OR ", either)
		}
		nothing := func(q bun.QueryBuilder) bun.QueryBuilder { return q }
		type builder = func(bun.QueryBuilder) bun.QueryBuilder
		chain := func(steps ...builder) builder {
			return func(q bun.QueryBuilder) bun.QueryBuilder {
				for _, step := range steps {
					q = step(q)
				}
				return q
			}
		}
		where := func(text string) builder {
			return func(q bun.QueryBuilder) bun.QueryBuilder { return q.Where(text) }
		}
		or := func(text string) builder {
			return func(q bun.QueryBuilder) bun.QueryBuilder { return q.WhereOr(text) }
		}
		group := func(separator string, inside builder) builder {
			return func(q bun.QueryBuilder) bun.QueryBuilder { return q.WhereGroup(separator, inside) }
		}
		for name, test := range map[string]struct {
			scope   builder
			refused bool
		}{
			"Where":                              {chain(where("1 = 1"), orgs.Where(keepMine)), false},
			"WhereOr first joins nothing":        {chain(or("1 = 1"), orgs.Where(keepMine)), false},
			"OR inside a group":                  {chain(group(" AND ", either), orgs.Where(keepMine)), false},
			"OR group first joins nothing":       {chain(group(" OR ", either), orgs.Where(keepMine)), false},
			"OR in a nested group":               {chain(group(" AND ", nested), orgs.Where(keepMine)), false},
			"AND NOT group":                      {chain(where("1 = 1"), group(" AND NOT ", where("1 = 0")), orgs.Where(keepMine)), false},
			"WhereGroup":                         {orgs.WhereGroup(keepMine, either), false},
			"WhereGroup with a nested group":     {orgs.WhereGroup(keepMine, nested), false},
			"WhereGroup that adds nothing":       {orgs.WhereGroup(keepMine, nothing), false},
			"WhereGroup after an AND":            {chain(where("1 = 1"), orgs.WhereGroup(keepMine, either)), false},
			"Where after WhereOr":                {chain(where("1 = 0"), or("1 = 1"), orgs.Where(keepMine)), true},
			"Where after an OR group":            {chain(where("1 = 0"), group(" OR ", where("1 = 1")), orgs.Where(keepMine)), true},
			"Where after an OR NOT group":        {chain(where("1 = 0"), group(" OR NOT ", where("1 = 0")), orgs.Where(keepMine)), true},
			"Where after an OR following groups": {chain(group(" AND ", either), or("1 = 1"), orgs.Where(keepMine)), true},
			"WhereGroup after WhereOr":           {chain(where("1 = 0"), or("1 = 1"), orgs.WhereGroup(keepMine, either)), true},
		} {
			t.Run(name+"/update", func(t *testing.T) {
				keepShelve(t, db)
				_, err := db.NewUpdate().Model((*keepBook)(nil)).Set("title = ?", "new").
					ApplyQueryBuilder(test.scope).Exec(ctx)
				keepCheckWrite(t, db, err, test.refused, "1:new 2:new -3:go 4:go 5:rust")
			})
			t.Run(name+"/delete", func(t *testing.T) {
				keepShelve(t, db)
				_, err := db.NewDelete().Model((*keepBook)(nil)).ApplyQueryBuilder(test.scope).Exec(ctx)
				keepCheckWrite(t, db, err, test.refused, "-1:go -2:rust -3:go 4:go 5:rust")
			})
			t.Run(name+"/force delete", func(t *testing.T) {
				keepShelve(t, db)
				_, err := db.NewDelete().Model((*keepBook)(nil)).ForceDelete().ApplyQueryBuilder(test.scope).Exec(ctx)
				keepCheckWrite(t, db, err, test.refused, "4:go 5:rust")
			})
		}

		t.Run("by primary key", func(t *testing.T) {
			keepShelve(t, db)
			for _, id := range []string{"1", "4"} {
				if _, err := db.NewDelete().Model(&keepBook{ID: id}).WherePK().ForceDelete().
					ApplyQueryBuilder(orgs.Where(keepMine)).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
			keepCheckWrite(t, db, nil, false, "2:rust -3:go 4:go 5:rust")
		})
		t.Run("in bulk", func(t *testing.T) {
			keepShelve(t, db)
			books := []keepBook{{ID: "1", Title: "new"}, {ID: "4", Title: "new"}}
			if _, err := db.NewUpdate().Model(&books).Column("title").Bulk().
				ApplyQueryBuilder(orgs.Where(keepMine)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			keepCheckWrite(t, db, nil, false, "1:new 2:rust -3:go 4:go 5:rust")
		})
	})
}

func keepCheckWrite(t *testing.T, db *bun.DB, err error, refused bool, left string) {
	t.Helper()
	if refused {
		left = keepUntouched
		if err == nil || !strings.Contains(err.Error(), "orgs.WhereGroup") {
			t.Errorf("err = %v, want a refusal naming orgs.WhereGroup", err)
		}
	} else if err != nil {
		t.Error(err)
	}
	if got := keepLeft(t, db); got != left {
		t.Errorf("books = %q, want %q", got, left)
	}
}
