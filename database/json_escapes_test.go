package database_test

import (
	"context"
	"testing"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
)

type jsonNote struct {
	ID    int64             `bun:"id,pk"`
	Notes map[string]string `bun:"notes,type:jsonb"`
}

func TestSQLiteKeepsTheTextOfAJSONColumn(t *testing.T) {
	jsonKeepsItsText(t, testdb.SQLite(t))
}

// Text comes back from a JSON column as it was stored, also when it looks like
// an escape. A NUL, which jsonb cannot hold, is stored as the text \u0000.
func jsonKeepsItsText(t *testing.T, db *database.DB) {
	t.Helper()
	ctx := context.Background()
	if _, err := db.Bun().NewCreateTable().Model((*jsonNote)(nil)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	const nul = `\u0000`
	id := int64(0)
	for text, want := range map[string]string{
		"plain":                       "plain",
		`C:` + nul + `dir`:            `C:` + nul + `dir`,
		`two \\` + nul:                `two \\` + nul,
		"a\x00b":                      "a" + nul + "b",
		"\\\x00":                      `\` + nul,
		`it's a \' and a "\"`:         `it's a \' and a "\"`,
		"ends in \\":                  "ends in \\",
		"line\nbreak \u0001 \u2028 é": "line\nbreak \u0001 \u2028 é",
	} {
		id++
		note := jsonNote{ID: id, Notes: map[string]string{"text": text}}
		if _, err := db.Bun().NewInsert().Model(&note).Exec(ctx); err != nil {
			t.Errorf("insert %q: %v", text, err)
			continue
		}
		var read jsonNote
		if err := db.Bun().NewSelect().Model(&read).Where("id = ?", id).Scan(ctx); err != nil {
			t.Errorf("select %q: %v", text, err)
			continue
		}
		if got := read.Notes["text"]; got != want {
			t.Errorf("%q came back as %q, want %q", text, got, want)
		}
		// What came back can be stored again.
		if _, err := db.Bun().NewUpdate().Model(&read).WherePK().Exec(ctx); err != nil {
			t.Errorf("update %q: %v", text, err)
		}
	}
}
