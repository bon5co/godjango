package orgs

import (
	"errors"
	"reflect"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/schema"
)

// Where scopes a query to one organization, over a model that carries an
// organization_id column. Use it with ApplyQueryBuilder on select, update and
// delete queries, so a handler cannot forget the filter:
//
//	err := db.NewSelect().Model(&books).
//		ApplyQueryBuilder(orgs.Where(current.Organization)).
//		Scan(ctx)
//
// It adds <table alias>.organization_id = <organization id>. The alias is the
// model's own (or its table name when it has none), so the condition stays
// correct when the query joins other tables.
//
// On a select it also replaces the table source of the model with the rows of
// the organization,
//
//	(SELECT * FROM <source> WHERE organization_id = <id>) AS <alias>
//
// where <source> is what the model selects from: the view of a "select:" tag,
// the table otherwise. So no Where, WhereOr or WhereGroup, added before or
// after, reaches a row of another organization. The source being a subquery:
//
//   - a query that already has a ModelTableExpr fails, and a ModelTableExpr set
//     after Where removes the scope of the source;
//   - PostgreSQL does not see the primary key through it, so GROUP BY has to
//     name every selected column;
//   - a column that SELECT * leaves out, such as rowid on SQLite or ctid on
//     PostgreSQL, is not available.
//
// An update or a delete gets the condition only. It fails when a condition it
// already has is joined with OR outside a group; put such conditions in
// WhereGroup. An OR added to an update or a delete after Where is not seen, and
// with it the query reaches rows of every organization.
func Where(organization Organization) func(bun.QueryBuilder) bun.QueryBuilder {
	return func(query bun.QueryBuilder) bun.QueryBuilder {
		switch scoped := query.Unwrap().(type) {
		case *bun.SelectQuery:
			scopeSelectSource(scoped, organization.ID)
		case *bun.UpdateQuery:
			if err := scopeRefusal(scoped); err != nil {
				scoped.Err(err)
			}
		case *bun.DeleteQuery:
			if err := scopeRefusal(scoped); err != nil {
				scoped.Err(err)
			}
		}
		return query.Where("?TableAlias.organization_id = ?", organization.ID)
	}
}

// WhereGroup scopes a query like Where and keeps the conditions it is given
// together: (conditions) AND organization_id = <organization id>. Use it when
// an update or a delete needs WhereOr:
//
//	_, err := db.NewDelete().Model((*Book)(nil)).
//		ApplyQueryBuilder(orgs.WhereGroup(current.Organization, func(books bun.QueryBuilder) bun.QueryBuilder {
//			return books.Where("title = ?", title).WhereOr("author = ?", author)
//		})).
//		Exec(ctx)
//
// What Where says about a select, an update and a delete holds here too. The
// conditions outside the function are the ones that must not be joined with OR,
// and an OR added after WhereGroup to an update or a delete is not seen.
func WhereGroup(
	organization Organization,
	conditions func(bun.QueryBuilder) bun.QueryBuilder,
) func(bun.QueryBuilder) bun.QueryBuilder {
	return func(query bun.QueryBuilder) bun.QueryBuilder {
		return Where(organization)(query.WhereGroup(" AND ", conditions))
	}
}

// scopedSource is the table source Where gives a select: the rows of one
// organization, under the alias of the model.
const scopedSource = "(SELECT * FROM ? WHERE organization_id = ?) AS ?TableAlias"

var (
	errScopeTableSource = errors.New(
		"godjango orgs: orgs.Where replaces the table source of the model, and this select already has a ModelTableExpr",
	)
	errScopeUnreadable = errors.New(
		"godjango orgs: this version of Bun does not show what the query holds, so orgs.Where cannot scope it",
	)
	errScopeOr = errors.New(
		"godjango orgs: a condition of this update or delete is joined with OR outside a group, " +
			"so it would reach other organizations; put such conditions in orgs.WhereGroup",
	)
	errScopeModel = errors.New("godjango orgs: orgs.Where needs a query with a model")
)

// selectSource writes what the model of a query selects from. It reads the
// model when the query is written out, so a model set after Where counts.
type selectSource struct{ query *bun.SelectQuery }

// AppendQuery implements schema.QueryAppender.
func (source selectSource) AppendQuery(gen schema.QueryGen, b []byte) ([]byte, error) {
	model, ok := source.query.GetModel().(bun.TableModel)
	if !ok {
		return nil, errScopeModel
	}
	return gen.AppendQuery(b, string(model.Table().SQLNameForSelects)), nil
}

// scopeSelectSource gives a select the scoped table source.
func scopeSelectSource(query *bun.SelectQuery, organizationID string) {
	text, set, ok := modelTableExpr(query)
	switch {
	case !ok:
		query.Err(errScopeUnreadable)
	case !set:
		query.ModelTableExpr(scopedSource, selectSource{query}, organizationID)
	case text != scopedSource:
		query.Err(errScopeTableSource)
	}
	// Otherwise Where has been applied before: its source stays, and the
	// conditions of both calls apply.
}

// modelTableExpr reads what ModelTableExpr was given, which Bun keeps to
// itself, and whether it was called at all. ok is false when this version of
// Bun keeps it differently.
func modelTableExpr(query any) (text string, set, ok bool) {
	field, ok := queryField(query, "modelTableName", reflect.Struct)
	if !ok {
		return "", false, false
	}
	queryText, arguments := field.FieldByName("Query"), field.FieldByName("Args")
	if queryText.Kind() != reflect.String || arguments.Kind() != reflect.Slice {
		return "", false, false
	}
	// Bun tells an expression that was never set the same way: no text and no
	// argument list, not even an empty one.
	return queryText.String(), queryText.String() != "" || !arguments.IsNil(), true
}

// queryField is the named field of the struct query points to, for reading.
func queryField(query any, name string, kind reflect.Kind) (reflect.Value, bool) {
	value := reflect.ValueOf(query)
	if value.Kind() != reflect.Pointer || value.IsNil() || value.Elem().Kind() != reflect.Struct {
		return reflect.Value{}, false
	}
	field := value.Elem().FieldByName(name)
	return field, field.IsValid() && field.Kind() == kind
}

// scopeRefusal says why an update or a delete cannot take the condition of an
// organization: a condition it has is joined with OR outside a group, or its
// conditions cannot be read. It reads the list of conditions Bun keeps, in which
// a group lies between an entry "(" and an entry ")", and never writes it.
func scopeRefusal(query any) error {
	conditions, ok := queryField(query, "where", reflect.Slice)
	if !ok {
		return errScopeUnreadable
	}
	depth := 0
	for index := range conditions.Len() {
		entry := conditions.Index(index)
		if entry.Kind() != reflect.Struct {
			return errScopeUnreadable
		}
		text, separator := entry.FieldByName("Query"), entry.FieldByName("Sep")
		if text.Kind() != reflect.String || separator.Kind() != reflect.String {
			return errScopeUnreadable
		}
		switch {
		case text.String() == "" && separator.String() == "(":
			depth++
		case text.String() == "" && separator.String() == ")":
			depth--
		case depth == 0 && index > 0 && strings.Contains(strings.ToUpper(separator.String()), "OR"):
			// The separator of the first entry is not written, so it joins
			// nothing.
			return errScopeOr
		}
	}
	return nil
}
