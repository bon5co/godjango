package sqliteaddress_test

import (
	"testing"

	"github.com/bon5co/godjango/internal/sqliteaddress"
)

func TestParse(t *testing.T) {
	type want = sqliteaddress.Address
	for _, test := range []struct {
		address string
		want    want
	}{
		{"sqlite:./db.sqlite", want{Path: "./db.sqlite", URI: "file:./db.sqlite"}},
		{"sqlite:/abs/db.sqlite", want{Path: "/abs/db.sqlite", URI: "file:/abs/db.sqlite"}},
		{"sqlite:///abs/db.sqlite", want{Path: "/abs/db.sqlite", URI: "file:/abs/db.sqlite"}},
		{"sqlite:////abs/db.sqlite", want{Path: "//abs/db.sqlite", URI: "file:////abs/db.sqlite"}},
		{"sqlite://abs/db.sqlite", want{Path: "//abs/db.sqlite", URI: "file:////abs/db.sqlite"}},
		{"./db.sqlite", want{Path: "./db.sqlite", URI: "file:./db.sqlite"}},
		{"sqlite::memory:", want{Path: ":memory:", URI: "file::memory:"}},

		// The name of a file is taken as it is.
		{"sqlite:/a/client#1/db", want{Path: "/a/client#1/db", URI: "file:/a/client%231/db"}},
		{"sqlite:/a/what?/db", want{Path: "/a/what?/db", URI: "file:/a/what%3F/db"}},
		{"sqlite:/a/sales%41/db", want{Path: "/a/sales%41/db", URI: "file:/a/sales%2541/db"}},
		{"sqlite:/a/my db", want{Path: "/a/my db", URI: "file:/a/my db"}},

		// Options follow the last "?" when all of it is name=value pairs.
		{"sqlite:./db?_txlock=deferred", want{Path: "./db", Options: "_txlock=deferred", URI: "file:./db"}},
		{"sqlite:./db?a=1&_b=&C=x=y", want{Path: "./db", Options: "a=1&_b=&C=x=y", URI: "file:./db"}},
		{"sqlite:./db?_pragma=busy_timeout(10)", want{Path: "./db", Options: "_pragma=busy_timeout(10)", URI: "file:./db"}},
		{"sqlite:./db?x=%41+1", want{Path: "./db", Options: "x=%41+1", URI: "file:./db"}},
		{"sqlite:./what?/db?mode=rw", want{Path: "./what?/db", Options: "mode=rw", URI: "file:./what%3F/db"}},
		{"sqlite:./db?a=1?b=2", want{Path: "./db?a=1", Options: "b=2", URI: "file:./db%3Fa=1"}},

		// Anything else after a "?" is part of the name.
		{"sqlite:./db?", want{Path: "./db?", URI: "file:./db%3F"}},
		{"sqlite:./db?final", want{Path: "./db?final", URI: "file:./db%3Ffinal"}},
		{"sqlite:./db?=1", want{Path: "./db?=1", URI: "file:./db%3F=1"}},
		{"sqlite:./db?a=1&", want{Path: "./db?a=1&", URI: "file:./db%3Fa=1&"}},
		{"sqlite:./db?a=1&b", want{Path: "./db?a=1&b", URI: "file:./db%3Fa=1&b"}},
		{"sqlite:./db?a1=1", want{Path: "./db?a1=1", URI: "file:./db%3Fa1=1"}},
		{"sqlite:./db?a-b=1", want{Path: "./db?a-b=1", URI: "file:./db%3Fa-b=1"}},
		{"sqlite:./db?é=1", want{Path: "./db?é=1", URI: "file:./db%3Fé=1"}},
		{"sqlite:./db?a=#1", want{Path: "./db?a=#1", URI: "file:./db%3Fa=%231"}},

		// A URI is SQLite's to read.
		{"sqlite:file:db%231", want{URI: "file:db%231"}},
		{"file:/abs/db?mode=ro&cache=shared", want{URI: "file:/abs/db", Options: "mode=ro&cache=shared"}},
		{"sqlite:file:db?mode=ro#part", want{URI: "file:db", Options: "mode=ro"}},
		{"sqlite:file:db#part?mode=ro", want{URI: "file:db"}},
		{"sqlite:file:///abs/db", want{URI: "file:///abs/db"}},
	} {
		got, err := sqliteaddress.Parse(test.address)
		if err != nil || got != test.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", test.address, got, err, test.want)
		}
	}
}

func TestParseRefusesAnAddressWithoutAPath(t *testing.T) {
	for _, address := range []string{"", "sqlite:", "sqlite:?mode=memory"} {
		if got, err := sqliteaddress.Parse(address); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", address, got)
		}
	}
}

func TestInMemory(t *testing.T) {
	for address, want := range map[string]bool{
		"sqlite::memory:":                   true,
		"sqlite::memory:?cache=shared":      true,
		"file::memory:":                     true,
		"sqlite:file::memory:?cache=shared": true,
		"file:%3Amemory%3A":                 true,
		"file:///:memory:":                  false,
		"file://localhost":                  false,
		"sqlite:name?mode=memory":           true,
		"file:name?mode=memory":             true,
		"file:name?mode=ro&mode=memory":     true,
		"file:/name?vfs=memdb":              true,
		"file:name?mode=memory&mode=rw":     false,
		"sqlite:./:memory:":                 false,
		"sqlite:./db.sqlite":                false,
		"sqlite:./mode=memory":              false,
		"sqlite:./db?mode=rw":               false,
		"sqlite:/a/%3Amemory%3A":            false,
	} {
		parsed, err := sqliteaddress.Parse(address)
		if err != nil {
			t.Errorf("Parse(%q): %v", address, err)
		} else if parsed.InMemory() != want {
			t.Errorf("%q: InMemory() = %v, want %v", address, !want, want)
		}
	}
}

func TestParameterAndEnabled(t *testing.T) {
	parsed, err := sqliteaddress.Parse("sqlite:db?mode=ro&mode=rw&x=a%20b")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"mode": "rw", "x": "a b", "missing": ""} {
		if got := parsed.Parameter(name); got != want {
			t.Errorf("Parameter(%q) = %q, want %q", name, got, want)
		}
	}
	for value, want := range map[string]bool{
		"1": true, "2": true, "on": true, "YES": true, "True": true,
		"": false, "0": false, "off": false, "no": false, "false": false, "maybe": false,
	} {
		if sqliteaddress.Enabled(value) != want {
			t.Errorf("Enabled(%q) = %v, want %v", value, !want, want)
		}
	}
}
