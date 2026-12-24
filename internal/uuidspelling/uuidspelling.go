// Package uuidspelling says which text is a UUID. Every package that takes an id
// as text asks here, so that all of them take the same ones.
package uuidspelling

import "github.com/google/uuid"

// Canonical returns the lower-case hyphenated form of the UUID that text spells,
// and false for text that is not one. A UUID is spelled as 8-4-4-4-12, that in
// "{}" or behind "urn:uuid:", or as 32 hex digits, in either case. uuid.Parse on
// its own takes any two bytes for the braces.
func Canonical(text string) (string, bool) {
	if uuid.Validate(text) != nil {
		return "", false
	}
	parsed, err := uuid.Parse(text)
	if err != nil {
		return "", false
	}
	return parsed.String(), true
}
