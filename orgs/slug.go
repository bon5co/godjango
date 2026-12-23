package orgs

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// SlugMaxLength is the longest slug S4 allows.
const SlugMaxLength = 50

// Form messages for slugs, verbatim from the spec.
const (
	SlugInvalidMessage = "Use 1-50 lowercase letters, digits or hyphens."
	SlugTakenMessage   = "That slug is already taken."
)

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,48}[a-z0-9])?$`)

// ValidSlug reports whether slug matches S4: 1 to 50 characters, lowercase
// ASCII letters, digits and inner hyphens.
func ValidSlug(slug string) bool {
	return slugPattern.MatchString(slug)
}

// SlugFromName derives the base slug S4a describes: NFKC-normalise, lowercase,
// turn every run of characters outside [a-z0-9] into one hyphen, trim hyphens,
// cut to 50 characters and trim hyphens again. A name with nothing usable in
// it becomes "org". The result is valid but not necessarily free; UniqueSlug
// finds a free one.
func SlugFromName(name string) string {
	normalised := strings.ToLower(norm.NFKC.String(name))
	var builder strings.Builder
	pendingHyphen := false
	for _, character := range normalised {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			if pendingHyphen {
				builder.WriteByte('-')
				pendingHyphen = false
			}
			builder.WriteRune(character)
			continue
		}
		pendingHyphen = true
	}
	// Leading hyphens never form: a hyphen is written only before a kept
	// character, and trailing runs are dropped by never writing the pending one.
	slug := builder.String()
	if len(slug) > SlugMaxLength {
		slug = strings.TrimRight(slug[:SlugMaxLength], "-")
	}
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return "org"
	}
	return slug
}

// slugCandidate is the n-th slug S4a tries for base: base itself for n 1, then
// base-2, base-3, ..., with base cut so the whole stays within 50 characters.
// Cutting depends on how many digits the suffix has, so base-9 and base-10 of
// a 50-character base do not share a prefix.
func slugCandidate(base string, n int) string {
	if n <= 1 {
		return base
	}
	digits := strconv.Itoa(n)
	return slugCut(base, len(digits)) + "-" + digits
}

// slugCut is base as cut to leave room for a hyphen and a suffix of the given
// number of digits within 50 characters.
func slugCut(base string, digits int) string {
	if room := SlugMaxLength - 1 - digits; len(base) > room {
		return base[:room]
	}
	return base
}

// UniqueSlug returns base when it is free, otherwise base-2, base-3, ... the
// lowest free suffix, cutting base so the whole stays within 50 characters.
//
// It asks taken about one candidate at a time, so it costs one query per taken
// suffix when taken is a database lookup. The store does not use it for that
// reason: it reads every taken candidate of a base in one query and calls
// lowestFreeSlug on the result. UniqueSlug stays for callers whose taken is
// cheap.
func UniqueSlug(ctx context.Context, base string, taken func(context.Context, string) (bool, error)) (string, error) {
	for n := 1; ; n++ {
		candidate := slugCandidate(base, n)
		used, err := taken(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !used {
			return candidate, nil
		}
	}
}

// lowestFreeSlug returns the first of base, base-2, base-3, ... that is not in
// taken. It reads nothing but its arguments, so a caller that holds the set of
// taken slugs finds the free one without a query per candidate.
func lowestFreeSlug(base string, taken map[string]struct{}) string {
	for n := 1; ; n++ {
		candidate := slugCandidate(base, n)
		if _, used := taken[candidate]; !used {
			return candidate
		}
	}
}

// Organization names are 1 to 100 characters after trimming.
const nameMaxLength = 100

// NameMaxLength is the longest organization name a form accepts, in
// characters.
const NameMaxLength = nameMaxLength

// CleanName trims a submitted organization name and returns the form errors
// it earns: required when empty, no null characters (the store refuses
// them), and at most 100 characters.
func CleanName(raw string) (string, []string) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return name, []string{"This field is required."}
	case strings.IndexByte(name, 0) >= 0:
		return name, []string{"Null characters are not allowed."}
	case utf8.RuneCountInString(name) > nameMaxLength:
		return name, []string{"Ensure this value has at most 100 characters."}
	default:
		return name, nil
	}
}
