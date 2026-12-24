package view

import (
	"strings"

	"github.com/a-h/templ"
)

// linkURL is what Link, LinkWithNote and Pagination write into href: the
// address when it is relative or its scheme is http, https, mailto or tel, and
// templ's harmless address otherwise.
func linkURL(address string) templ.SafeURL {
	scheme, found := urlScheme(address)
	if !found {
		return templ.SafeURL(address)
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "mailto", "tel":
		return templ.SafeURL(address)
	}
	return templ.FailedSanitizationURL
}

// ignoredInURLs are the characters a browser drops wherever they are in an
// address.
var ignoredInURLs = strings.NewReplacer("\t", "", "\n", "", "\r", "")

// urlScheme returns the scheme of an address, read the way a browser reads it:
// controls and spaces in front are skipped, tabs and line breaks are ignored,
// and a scheme is a letter followed by letters, digits, "+", "-" or "." up to
// a colon. Anything else is a relative address, also one with a colon further
// on, such as "?sort=name:asc".
func urlScheme(address string) (string, bool) {
	read := strings.TrimLeftFunc(address, func(character rune) bool { return character <= ' ' })
	read = ignoredInURLs.Replace(read)
	for index := 0; index < len(read); index++ {
		character := read[index]
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z':
		case index > 0 && (character >= '0' && character <= '9' ||
			character == '+' || character == '-' || character == '.'):
		case index > 0 && character == ':':
			return read[:index], true
		default:
			return "", false
		}
	}
	return "", false
}
