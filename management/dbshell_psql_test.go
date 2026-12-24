//go:build integration

package management

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/testdb"
)

// Needs psql on PATH: it has to accept what is left of an address once the
// password and the parameters of pgx are out of it.
func TestDatabaseShellRewrittenAddressesWorkWithPsql(t *testing.T) {
	parsed, err := url.Parse(testdb.PostgresDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	database := strings.TrimPrefix(parsed.Path, "/")
	password, set := parsed.User.Password()
	if !set {
		password = "unused by trust authentication"
	}
	withPassword := *parsed
	withPassword.User = url.UserPassword(parsed.User.Username(), password)
	query := withPassword.Query()
	query.Set("pool_max_conns", "2")
	query.Set("default_query_exec_mode", "exec")
	withPassword.RawQuery = query.Encode()
	keywords := "host=" + parsed.Hostname() + " port=" + parsed.Port() + " user=" + parsed.User.Username() +
		" dbname=" + database + " password='" + strings.ReplaceAll(password, "'", `\'`) + "' pool_max_conns=2"

	for name, dsn := range map[string]string{"URL": withPassword.String(), "keywords": keywords} {
		var out bytes.Buffer
		err := RunDatabaseShell(context.Background(), dsn, []string{"--", "-X", "-tAc", "SELECT current_database()"},
			Streams{In: &bytes.Buffer{}, Out: &out, Err: &out})
		if err != nil || strings.TrimSpace(out.String()) != database {
			t.Errorf("%s: psql printed %q, %v", name, out.String(), err)
		}
	}
}
