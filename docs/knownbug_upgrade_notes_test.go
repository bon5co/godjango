package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// A project that moves to a newer version learns from the documents what starts
// to be served and what stops compiling.
func TestIssue57UpgradeNotesNameWhatChanges(t *testing.T) {
	knownbug.Expect(t, 57, "no document tells an upgrading project that it opens public sign-up")
	documents, err := filepath.Glob("*.md")
	if err != nil {
		t.Fatal(err)
	}
	var text []byte
	for _, name := range append(documents, "../README.md") {
		content, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text = append(text, content...)
	}
	for change, pattern := range map[string]string{
		"that it opens public sign-up":                     `(?i)upgrad[^.]*sign[ -]?up|sign[ -]?up[^.]*upgrad`,
		"that Bun's Count, Limit and Offset use int64 now": `(Count|Limit|Offset)[^.]{0,80}int64|int64[^.]{0,80}(Count|Limit|Offset)`,
	} {
		if !regexp.MustCompile(pattern).Match(text) {
			t.Errorf("no document tells an upgrading project %s", change)
		}
	}
}
