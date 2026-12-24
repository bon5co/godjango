package orgs

import (
	"errors"
	"testing"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
)

// Where reads what Bun keeps about a query and does not export. This pins that
// reading against the version of Bun in go.mod.
func TestScopeReadsTheConditionsBunKeeps(t *testing.T) {
	db := bun.NewDB(nil, sqlitedialect.New())
	either := func(q bun.QueryBuilder) bun.QueryBuilder { return q.Where("a").WhereOr("b") }
	for name, test := range map[string]struct {
		query any
		want  error
	}{
		"update without conditions": {db.NewUpdate(), nil},
		"update with AND":           {db.NewUpdate().Where("a").Where("b"), nil},
		"update with a group":       {db.NewUpdate().Where("a").ApplyQueryBuilder(keepGroup(" AND ", either)), nil},
		"update with OR":            {db.NewUpdate().Where("a").WhereOr("b"), errScopeOr},
		"delete with an OR group":   {db.NewDelete().Where("a").ApplyQueryBuilder(keepGroup(" OR ", either)), errScopeOr},
		"delete with a group":       {db.NewDelete().ApplyQueryBuilder(keepGroup(" AND ", either)), nil},
	} {
		if got := scopeRefusal(test.query); !errors.Is(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
	for name, query := range map[string]*bun.SelectQuery{
		"nothing set": db.NewSelect(),
		"a model":     db.NewSelect().Model((*Organization)(nil)),
	} {
		if text, set, ok := modelTableExpr(query); !ok || set || text != "" {
			t.Errorf("%s: modelTableExpr = %q, %v, %v", name, text, set, ok)
		}
	}
	if text, set, ok := modelTableExpr(db.NewSelect().ModelTableExpr("x AS y")); !ok || !set || text != "x AS y" {
		t.Errorf("after ModelTableExpr: %q, %v, %v", text, set, ok)
	}
}

func keepGroup(separator string, inside func(bun.QueryBuilder) bun.QueryBuilder) func(bun.QueryBuilder) bun.QueryBuilder {
	return func(q bun.QueryBuilder) bun.QueryBuilder { return q.WhereGroup(separator, inside) }
}

// A version of Bun that keeps these things differently makes every update and
// delete with Where fail, not pass unchecked.
func TestScopeRefusesWhatItCannotRead(t *testing.T) {
	type renamed struct{ conditions []string }
	type otherKind struct{ where int }
	type otherEntries struct{ where []string }
	type otherFields struct{ where []struct{ Text, Sep string } }
	for name, query := range map[string]any{
		"no list":          &renamed{},
		"not a list":       &otherKind{},
		"list of strings":  &otherEntries{where: []string{"a"}},
		"entries without":  &otherFields{where: []struct{ Text, Sep string }{{"a", " AND "}}},
		"not a pointer":    renamed{},
		"nil pointer":      (*renamed)(nil),
		"nothing":          nil,
		"pointer to other": new(int),
	} {
		if got := scopeRefusal(query); !errors.Is(got, errScopeUnreadable) {
			t.Errorf("%s: %v, want %v", name, got, errScopeUnreadable)
		}
		if _, _, ok := modelTableExpr(query); ok {
			t.Errorf("%s: modelTableExpr read it", name)
		}
	}
}
