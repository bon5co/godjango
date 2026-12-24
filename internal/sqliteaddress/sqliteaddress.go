// Package sqliteaddress reads the address of a SQLite database. Everything that
// opens the database reads it here, so that all of them name the same file.
package sqliteaddress

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// Address is a SQLite address taken apart.
type Address struct {
	// Path is the name of the file, character for character. It is empty when
	// the address is a URI, which SQLite reads by its own rules.
	Path string
	// Options is what follows the "?" of the address, as it is written.
	Options string
	// URI is the "file:" URI of the database, without the options.
	URI string
}

// Parse reads "sqlite:PATH", "sqlite:PATH?name=value&name=value",
// "sqlite:file:..." and "file:...". An address without a scheme is a PATH.
func Parse(address string) (Address, error) {
	rest := strings.TrimPrefix(address, "sqlite:")
	if strings.HasPrefix(rest, "file:") {
		// SQLite ignores the fragment of a URI. It is dropped here so that
		// options appended to the query are not read as part of it.
		uri, _, _ := strings.Cut(rest, "#")
		uri, options, _ := strings.Cut(uri, "?")
		return Address{URI: uri, Options: options}, nil
	}
	// "sqlite:///abs/path" is the URL spelling of "sqlite:/abs/path".
	if strings.HasPrefix(rest, "///") {
		rest = rest[2:]
	}
	path, options := rest, ""
	if mark := strings.LastIndexByte(rest, '?'); mark >= 0 && isOptions(rest[mark+1:]) {
		path, options = rest[:mark], rest[mark+1:]
	}
	if path == "" {
		return Address{}, errors.New("SQLite path is required")
	}
	return Address{Path: path, Options: options, URI: fileURI(path)}, nil
}

// Parameter returns the value the options give name, the last one when the name
// is repeated, and "" when they do not have it.
func (address Address) Parameter(name string) string {
	// A pair that cannot be decoded is left out; the driver reports it.
	values, _ := url.ParseQuery(address.Options)
	if len(values[name]) == 0 {
		return ""
	}
	return values[name][len(values[name])-1]
}

// InMemory reports whether the database lives in memory only, and so is gone
// with its last connection.
func (address Address) InMemory() bool {
	if address.Parameter("mode") == "memory" || address.Parameter("vfs") == "memdb" {
		return true
	}
	name := strings.TrimPrefix(address.URI, "file:")
	if rest, found := strings.CutPrefix(name, "//"); found {
		// What comes before the next slash is the authority, not the name.
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return false
		}
		name = rest[slash:]
	}
	decoded, err := url.PathUnescape(name)
	return err == nil && decoded == ":memory:"
}

// Enabled reports whether value is one SQLite and the driver read as true.
func Enabled(value string) bool {
	switch strings.ToLower(value) {
	case "on", "yes", "true":
		return true
	}
	number, err := strconv.Atoi(value)
	return err == nil && number != 0
}

// isOptions reports whether text is a list of name=value pairs joined by "&",
// with names of letters and underscores and values without "?", "#" and "&".
func isOptions(text string) bool {
	for _, pair := range strings.Split(text, "&") {
		name, value, found := strings.Cut(pair, "=")
		if !found || name == "" || strings.ContainsAny(value, "?#") {
			return false
		}
		for _, letter := range name {
			if letter != '_' && (letter < 'a' || letter > 'z') && (letter < 'A' || letter > 'Z') {
				return false
			}
		}
	}
	return true
}

// fileURI spells path as a URI that SQLite decodes to the same path.
func fileURI(path string) string {
	escaped := strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23").Replace(path)
	// After "file:" two slashes start an authority, so an empty one goes first.
	if strings.HasPrefix(escaped, "//") {
		return "file://" + escaped
	}
	return "file:" + escaped
}
