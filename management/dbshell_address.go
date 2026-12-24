package management

import (
	"errors"
	"net/url"
	"strings"

	"github.com/bon5co/godjango/internal/sqliteaddress"
)

// errUnreadableAddress names no part of the address: any of it may be secret.
var errUnreadableAddress = errors.New(
	"the database URL cannot be read; percent-encode special characters in the user name and the password")

// sqliteShellDatabase is what sqlite3 opens for an address: the file the
// application opens. The options are for the driver and are left out.
func sqliteShellDatabase(dsn string) (string, error) {
	address, err := sqliteaddress.Parse(dsn)
	if err != nil {
		return "", err
	}
	if address.Path == "" {
		// A URI is SQLite's to read, options included.
		if address.Options == "" {
			return address.URI, nil
		}
		return address.URI + "?" + address.Options, nil
	}
	if strings.ContainsAny(address.Path, "#?%") {
		return address.URI, nil
	}
	// sqlite3 reads an argument that starts with "-" as an option. A relative
	// path can say where it starts.
	if strings.HasPrefix(address.Path, "-") {
		return "./" + address.Path, nil
	}
	return address.Path, nil
}

// psqlConnection splits the address the application uses into what psql gets
// as an argument and the password, which it gets in PGPASSWORD. Parameters only
// pgx knows are left out, because psql refuses them. The rest is not rewritten.
func psqlConnection(dsn string) (connection, password string, err error) {
	for _, scheme := range []string{"postgres://", "postgresql://"} {
		if rest, found := strings.CutPrefix(dsn, scheme); found {
			connection, password, err = psqlURL(rest)
			if err != nil {
				return "", "", err
			}
			return scheme + connection, password, nil
		}
	}
	// A string without "=" is the name of a database, unless it looks like a URL
	// of another scheme, which may hold a password.
	if !strings.Contains(dsn, "=") {
		if strings.Contains(dsn, "://") {
			return "", "", errUnreadableAddress
		}
		// psql reads an argument that starts with "-" as an option. Written as
		// a parameter it is the name of the database.
		if strings.HasPrefix(dsn, "-") {
			return "dbname='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(dsn) + "'", "", nil
		}
		return dsn, "", nil
	}
	return psqlKeywords(dsn)
}

func onlyPgxKnows(name string) bool {
	switch name {
	case "default_query_exec_mode", "statement_cache_capacity", "description_cache_capacity":
		return true
	}
	return strings.HasPrefix(name, "pool_")
}

// psqlURL works on what follows the scheme of a URL.
func psqlURL(rest string) (string, string, error) {
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority, tail := rest[:end], rest[end:]
	var password string
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		user, secret, _ := strings.Cut(authority[:at], ":")
		decoded, err := url.PathUnescape(secret)
		if err != nil {
			return "", "", errUnreadableAddress
		}
		password = decoded
		authority = authority[at+1:]
		if user != "" {
			// libpq ends the user name at the first "@".
			authority = strings.ReplaceAll(user, "@", "%40") + "@" + authority
		}
	} else if first, _, _ := strings.Cut(rest, "/"); strings.Contains(first, "@") || !numericPorts(authority) {
		// An unencoded "/", "?" or "#" in a password ends the host early, and
		// what is left of the password would reach the arguments.
		return "", "", errUnreadableAddress
	}

	path, query, found := strings.Cut(tail, "?")
	if !found {
		return authority + tail, password, nil
	}
	var kept []string
	named := false // whether a password parameter was seen
	for _, pair := range strings.Split(query, "&") {
		rawName, rawValue, _ := strings.Cut(pair, "=")
		name, err := url.PathUnescape(rawName)
		if err != nil {
			return "", "", errUnreadableAddress
		}
		switch {
		case name == "password":
			value, err := url.PathUnescape(rawValue)
			if err != nil {
				return "", "", errUnreadableAddress
			}
			// The parameter wins over the user part, and pgx takes the first.
			if !named {
				password, named = value, true
			}
		case !onlyPgxKnows(name):
			kept = append(kept, pair)
		}
	}
	if len(kept) != 0 {
		path += "?" + strings.Join(kept, "&")
	}
	return authority + path, password, nil
}

// numericPorts reports whether every port in a list of hosts is a number.
func numericPorts(hosts string) bool {
	for _, host := range strings.Split(hosts, ",") {
		colon := strings.LastIndexByte(host, ':')
		if colon < 0 || strings.HasSuffix(host, "]") {
			continue
		}
		if strings.Trim(host[colon+1:], "0123456789") != "" {
			return false
		}
	}
	return true
}

// isKeyword reports whether name can be the name of a parameter. None starts
// with "-", which psql would read as an option.
func isKeyword(name string) bool {
	const allowed = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-"
	return name != "" && name[0] != '-' && strings.Trim(name, allowed) == ""
}

const libpqSpace = " \t\n\v\f\r"

// psqlKeywords works on the "key=value key=value" form, read as libpq reads it.
func psqlKeywords(dsn string) (string, string, error) {
	var kept strings.Builder
	var password string
	rest := strings.TrimLeft(dsn, libpqSpace)
	for rest != "" {
		separator := strings.IndexByte(rest, '=')
		if separator < 0 {
			return "", "", errUnreadableAddress
		}
		name := strings.TrimRight(rest[:separator], libpqSpace)
		if !isKeyword(name) {
			return "", "", errUnreadableAddress
		}
		afterSeparator := strings.TrimLeft(rest[separator+1:], libpqSpace)
		value, length, err := libpqValue(afterSeparator)
		if err != nil {
			return "", "", err
		}
		next := strings.TrimLeft(afterSeparator[length:], libpqSpace)
		switch {
		case name == "password":
			password = value // the last one counts
		case !onlyPgxKnows(name):
			kept.WriteString(rest[:len(rest)-len(next)])
		}
		rest = next
	}
	return strings.TrimRight(kept.String(), libpqSpace), password, nil
}

// libpqValue reads one value from the start of text and returns it with the
// number of bytes it took. A backslash takes the next byte as it is, and single
// quotes hold white space.
func libpqValue(text string) (string, int, error) {
	var value strings.Builder
	quoted := strings.HasPrefix(text, "'")
	position := 0
	if quoted {
		position = 1
	}
	for ; position < len(text); position++ {
		switch next := text[position]; {
		case next == '\\':
			if position+1 < len(text) {
				position++
				value.WriteByte(text[position])
			}
		case quoted && next == '\'':
			return value.String(), position + 1, nil
		case !quoted && strings.IndexByte(libpqSpace, next) >= 0:
			return value.String(), position, nil
		default:
			value.WriteByte(next)
		}
	}
	if quoted {
		return "", 0, errUnreadableAddress
	}
	return value.String(), position, nil
}
