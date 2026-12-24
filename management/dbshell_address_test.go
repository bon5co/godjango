//go:build unix

package management

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// dataFakeShell stands in for program: it prints each argument on a line and
// then the password it was given in the environment.
func dataFakeShell(t *testing.T, program string) {
	t.Helper()
	directory := t.TempDir()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	script := "#!" + shell + "\nfor argument in \"$@\"; do printf '%s\\n' \"$argument\"; done\n" +
		"printf 'PGPASSWORD=%s\\n' \"${PGPASSWORD-unset}\"\n"
	if err := os.WriteFile(filepath.Join(directory, program), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", directory)
}

func dataShell(t *testing.T, driver, dsn string, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := RunDatabaseShellForDriver(context.Background(), driver, dsn, args,
		Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
	return out.String(), err
}

func TestDatabaseShellPassesThePasswordInTheEnvironment(t *testing.T) {
	dataFakeShell(t, "psql")
	t.Setenv("PGPASSWORD", "inherited")
	for _, test := range []struct{ name, dsn, argument, password string }{
		{
			"user part", "postgres://app:s3cret@db.example.com:5432/books?sslmode=require",
			"postgres://app@db.example.com:5432/books?sslmode=require", "s3cret",
		},
		{
			"encoded", "postgresql://app:p%40ss%3Aw%2F%3F%23%25+d@db.example.com/books",
			"postgresql://app@db.example.com/books", "p@ss:w/?#%+d",
		},
		{"unencoded at sign", "postgres://app:pa@ss@db.example.com/books", "postgres://app@db.example.com/books", "pa@ss"},
		{"colon", "postgres://app:a:b@db.example.com/books", "postgres://app@db.example.com/books", "a:b"},
		{"at sign in the user", "postgres://admin@server:s3cret@db.example.com/books", "postgres://admin%40server@db.example.com/books", "s3cret"},
		{"no user", "postgres://:s3cret@db.example.com/books", "postgres://db.example.com/books", "s3cret"},
		{"no database", "postgres://app:s3cret@db.example.com", "postgres://app@db.example.com", "s3cret"},
		{"IPv6 and several hosts", "postgres://app:s3cret@[::1]:5432,db.example.com:6432/books", "postgres://app@[::1]:5432,db.example.com:6432/books", "s3cret"},
		{
			"parameter", "postgres://db.example.com/books?password=s%263+t&sslmode=require",
			"postgres://db.example.com/books?sslmode=require", "s&3+t",
		},
		{"parameter only", "postgres://db.example.com/books?password=s3cret", "postgres://db.example.com/books", "s3cret"},
		{"encoded parameter name", "postgres://db.example.com/books?pass%77ord=s3cret", "postgres://db.example.com/books", "s3cret"},
		{"parameter wins", "postgres://app:old@db.example.com/books?password=s3cret&password=later", "postgres://app@db.example.com/books", "s3cret"},
		{"other secrets stay", "postgres://db.example.com/books?sslpassword=k", "postgres://db.example.com/books?sslpassword=k", "inherited"},
		{"no password", "postgres://app@db.example.com/books?sslmode=require", "postgres://app@db.example.com/books?sslmode=require", "inherited"},
		{"empty password", "postgres://app:@db.example.com/books", "postgres://app@db.example.com/books", "inherited"},
		{"encoded text stays", "postgres://app@db.example.com/my%20books?application_name=a%20b", "postgres://app@db.example.com/my%20books?application_name=a%20b", "inherited"},
		{
			"pgx parameters", "postgres://db.example.com/books?default_query_exec_mode=exec&sslmode=require&statement_cache_capacity=1" +
				"&description_cache_capacity=2&pool_max_conns=5&pool_min_conns=1&pool_max_conn_lifetime=1h&pool_health_check_period=1m&connect_timeout=3",
			"postgres://db.example.com/books?sslmode=require&connect_timeout=3", "inherited",
		},
		{"only pgx parameters", "postgres://db.example.com/books?pool_max_conns=5", "postgres://db.example.com/books", "inherited"},

		{"keywords", "host=db.example.com user=app password=s3cret dbname=books", "host=db.example.com user=app dbname=books", "s3cret"},
		{"keywords spaced", "  host = db.example.com  password  =  s3cret   dbname=books ", "host = db.example.com  dbname=books", "s3cret"},
		{"keywords quoted", `host=h password='a b \'c\' \\ d' dbname='my books'`, "host=h dbname='my books'", `a b 'c' \ d`},
		{"keywords escaped", `host=h password=a\ b\'\\c\d`, "host=h", `a b'\cd`},
		{"keywords last wins", "password=old host=h password=s3cret", "host=h", "s3cret"},
		{"keywords password last", "host=h password=s3cret", "host=h", "s3cret"},
		{
			"keywords pgx parameters",
			"host=h default_query_exec_mode='simple_protocol' pool_max_conns=5 statement_cache_capacity=0 description_cache_capacity=0 sslmode=require",
			"host=h sslmode=require", "inherited",
		},
		{"keywords keep their text", `host=h options='-c search_path=a\\ b'`, `host=h options='-c search_path=a\\ b'`, "inherited"},
		{"database name", "books", "books", "inherited"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := dataShell(t, "postgres", test.dsn, "--", "-c", "select 1")
			want := test.argument + "\n-c\nselect 1\nPGPASSWORD=" + test.password + "\n"
			if err != nil || got != want {
				t.Errorf("%q: psql got %q, %v; want %q", test.dsn, got, err, want)
			}
		})
	}

	t.Run("nothing but the password", func(t *testing.T) {
		got, err := dataShell(t, "postgres", "password=s3cret")
		if err != nil || got != "PGPASSWORD=s3cret\n" {
			t.Errorf("psql got %q, %v", got, err)
		}
	})
}

// An address that cannot be taken apart is not passed on: a password in it
// would reach the arguments.
func TestDatabaseShellRefusesAnAddressItCannotRead(t *testing.T) {
	dataFakeShell(t, "psql")
	for _, dsn := range []string{
		"postgres://app:hunter2%zz@db.example.com/books",
		"postgres://db.example.com/books?password=hunter2%",
		"postgres://app:hunter2?x@db.example.com/books",
		"postgres://app:hunter2#x@db.example.com/books",
		"host=h password='hunter2",
		"host=h password=hunter2 dbname",
		"host=h my password=hunter2",
		"=hunter2",
		"postgres://app:hunter2/x@db.example.com/books",
		"postgresql+psycopg://app:hunter2@db.example.com/books",
		"POSTGRES://app:hunter2@db.example.com/books?sslmode=require",
		" postgres://app:hunter2@db.example.com/books",
		"\"postgres://app:hunter2@db.example.com/books?sslmode=require\"",
	} {
		got, err := dataShell(t, "postgres", dsn)
		if err == nil || got != "" {
			t.Errorf("%q: psql got %q, %v", dsn, got, err)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: the error holds the password: %v", dsn, err)
		}
	}
}

func TestDatabaseShellNamesTheSQLiteFileOrItsURI(t *testing.T) {
	dataFakeShell(t, "sqlite3")
	for dsn, database := range map[string]string{
		"sqlite:./db.sqlite":                            "./db.sqlite",
		"sqlite:///abs/db.sqlite?_txlock=deferred":      "/abs/db.sqlite",
		"sqlite::memory:":                               ":memory:",
		"sqlite:./what?":                                "file:./what%3F",
		"sqlite:/a#b/db?_txlock=deferred":               "file:/a%23b/db",
		"sqlite:/100%/db":                               "file:/100%25/db",
		"sqlite:file:db.sqlite":                         "file:db.sqlite",
		"sqlite:file:db%231?mode=ro":                    "file:db%231?mode=ro",
		"file:/abs/db?mode=memory&cache=shared#ignored": "file:/abs/db?mode=memory&cache=shared",
	} {
		got, err := dataShell(t, "sqlite", dsn)
		if err != nil || strings.Split(got, "\n")[0] != database {
			t.Errorf("%q: sqlite3 got %q, %v; want %q", dsn, got, err, database)
		}
	}
	if got, err := dataShell(t, "sqlite", "sqlite:"); err == nil {
		t.Errorf("sqlite3 got %q for an address without a path", got)
	}
}
