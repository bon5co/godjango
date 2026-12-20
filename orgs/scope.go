package orgs

import "github.com/uptrace/bun"

// Where scopes a query to one organization: it adds
// <table alias>.organization_id = <organization id>. Use it with
// ApplyQueryBuilder on select, update and delete queries over a model that
// carries an organization_id column, so a handler cannot forget the filter:
//
//	err := db.NewSelect().Model(&books).
//		ApplyQueryBuilder(orgs.Where(current.Organization)).
//		Scan(ctx)
//
// The alias is the model's own alias (or its table name when it has none), so
// the condition stays correct when the query joins other tables.
func Where(organization Organization) func(bun.QueryBuilder) bun.QueryBuilder {
	return func(query bun.QueryBuilder) bun.QueryBuilder {
		return query.Where("?TableAlias.organization_id = ?", organization.ID)
	}
}
