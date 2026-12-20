package orgs

import (
	"context"
	"fmt"
	"regexp"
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

// UniqueSlug returns base when it is free, otherwise base-2, base-3, ... the
// lowest free suffix, cutting base so the whole stays within 50 characters.
func UniqueSlug(ctx context.Context, base string, taken func(context.Context, string) (bool, error)) (string, error) {
	candidate := base
	for suffix := 2; ; suffix++ {
		used, err := taken(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !used {
			return candidate, nil
		}
		tail := fmt.Sprintf("-%d", suffix)
		cut := base
		if len(cut)+len(tail) > SlugMaxLength {
			cut = cut[:SlugMaxLength-len(tail)]
		}
		candidate = cut + tail
	}
}

// Organization names are 1 to 100 characters after trimming.
const nameMaxLength = 100

// NameMaxLength is the longest organization name a form accepts, in
// characters.
const NameMaxLength = nameMaxLength

// CleanName trims a submitted organization name and returns the form errors
// it earns: required when empty, and at most 100 characters.
func CleanName(raw string) (string, []string) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return name, []string{"This field is required."}
	case utf8.RuneCountInString(name) > nameMaxLength:
		return name, []string{"Ensure this value has at most 100 characters."}
	default:
		return name, nil
	}
}
