package database

import (
	"bytes"

	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
)

// postgresDialect and sqliteDialect are Bun's dialects with appendJSON in place
// of their AppendJSON.
type postgresDialect struct{ *pgdialect.Dialect }

func (postgresDialect) AppendJSON(query, value []byte) []byte { return appendJSON(query, value) }

type sqliteDialect struct{ *sqlitedialect.Dialect }

func (sqliteDialect) AppendJSON(query, value []byte) []byte { return appendJSON(query, value) }

// appendJSON writes a JSON document as an SQL string literal. PostgreSQL has no
// NUL in jsonb, so the escape \u0000 is stored as those six characters.
//
// A backslash that is itself escaped starts no escape: in "C:\\u0000" the
// characters u0000 are plain text. Bun v1.3.0 takes them for the escape, which
// PostgreSQL then refuses and SQLite stores as another text.
func appendJSON(query, value []byte) []byte {
	query = append(query, '\'')
	for index := 0; index < len(value); index++ {
		switch character := value[index]; {
		case character == 0:
		case character == '\'':
			query = append(query, '\'', '\'')
		case character != '\\':
			query = append(query, character)
		case bytes.HasPrefix(value[index+1:], []byte("u0000")):
			query = append(query, `\\u0000`...)
			index += len("u0000")
		case bytes.HasPrefix(value[index+1:], []byte(`\`)):
			query = append(query, `\\`...)
			index++
		default:
			query = append(query, '\\')
		}
	}
	return append(query, '\'')
}
