package migrations

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/uptrace/bun"
)

// foreignKey tells one foreign key from another by what it connects, because
// SQLite numbers the keys of a table anew when the table is rebuilt.
type foreignKey struct{ table, parent, columns string }

type violations struct {
	table, parent string // as they are written
	rows          int
}

// keyCheck is what PRAGMA foreign_key_check says, asked table by table so that
// one key SQLite cannot check (foreign key mismatch) does not hide the others.
type keyCheck struct {
	broken    map[foreignKey]violations
	unchecked map[string]error // by table, lower case
}

func checkForeignKeys(ctx context.Context, tx bun.Tx) (keyCheck, error) {
	check := keyCheck{
		broken:    make(map[foreignKey]violations),
		unchecked: make(map[string]error),
	}
	tables, err := queryStrings(ctx, tx, "SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
	if err != nil {
		return check, err
	}
	for _, table := range tables {
		if err := check.table(ctx, tx, table); err != nil {
			// A cancelled check says nothing about the table.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return check, ctxErr
			}
			check.unchecked[strings.ToLower(table)] = err
		}
	}
	return check, nil
}

func (check keyCheck) table(ctx context.Context, tx bun.Tx, table string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT "parent", "fkid", count(*) FROM pragma_foreign_key_check(?) GROUP BY 1, 2`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	type found struct {
		parent      string
		number, row int
	}
	var all []found
	for rows.Next() {
		var next found
		if err := rows.Scan(&next.parent, &next.number, &next.row); err != nil {
			return err
		}
		all = append(all, next)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, next := range all {
		columns, err := queryStrings(ctx, tx,
			`SELECT "from" || '>' || coalesce("to", '') FROM pragma_foreign_key_list(?) WHERE "id" = ? ORDER BY "seq"`,
			table, next.number)
		if err != nil {
			return err
		}
		key := foreignKey{
			table:   strings.ToLower(table),
			parent:  strings.ToLower(next.parent),
			columns: strings.ToLower(strings.Join(columns, ",")),
		}
		check.broken[key] = violations{
			table:  table,
			parent: next.parent,
			rows:   check.broken[key].rows + next.row,
		}
	}
	return nil
}

// newViolations reports the keys with more rows that point nowhere than before
// had. What was broken already is left alone.
func (check keyCheck) newViolations(before keyCheck) error {
	for table, err := range check.unchecked {
		if before.unchecked[table] == nil {
			return fmt.Errorf("foreign keys of table %q cannot be checked: %w", table, err)
		}
	}
	var problems []string
	for key, now := range check.broken {
		if before.unchecked[key.table] != nil {
			continue
		}
		if more := now.rows - before.broken[key].rows; more > 0 {
			problems = append(problems, fmt.Sprintf(
				"table %q has %d more row(s) pointing at no row of table %q", now.table, more, now.parent))
		}
	}
	if len(problems) == 0 {
		return nil
	}
	slices.Sort(problems)
	return fmt.Errorf("FOREIGN KEY constraint failed: %s", strings.Join(problems, "; "))
}

func queryStrings(ctx context.Context, tx bun.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}
