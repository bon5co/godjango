package uuidspelling

import (
	"strings"
	"testing"
)

func TestCanonicalReadsTheSpellingsOfAUUIDAndNothingElse(t *testing.T) {
	const id = "6f1f3f0e-7b2a-4c1d-9e8f-00000000000a"
	bare := strings.ReplaceAll(id, "-", "")
	for _, text := range []string{
		id, strings.ToUpper(id), "{" + id + "}", "{" + strings.ToUpper(id) + "}",
		"urn:uuid:" + id, "URN:UUID:" + id, bare, strings.ToUpper(bare),
	} {
		if got, ok := Canonical(text); !ok || got != id {
			t.Errorf("Canonical(%q) = %q, %t", text, got, ok)
		}
	}
	for _, text := range []string{
		"", "42", "acme",
		"x" + id + "y", "(" + id + ")", "[" + id + "]", "<" + id + ">", "'" + id + "'", " " + id + " ",
		"{" + id + "x", "x" + id + "}", "}" + id + "{", id + "x", "x" + id,
		"urn:uuid;" + id, "uuid:" + id, "{" + bare + "}", "urn:uuid:" + bare,
		bare[1:], bare + "0", strings.Replace(id, "-", "_", 1), strings.Replace(id, "a", "g", 1),
	} {
		if got, ok := Canonical(text); ok || got != "" {
			t.Errorf("Canonical(%q) = %q, %t, want nothing", text, got, ok)
		}
	}
}
