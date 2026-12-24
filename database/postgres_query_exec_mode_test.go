//go:build integration

package database_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/jackc/pgx/v5"
)

// dataKeywordAddress rewrites the URL of the test server in key=value form.
func dataKeywordAddress(t *testing.T, address string) string {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{"host=" + parsed.Hostname(), "port=" + parsed.Port(), "dbname=" + strings.TrimPrefix(parsed.Path, "/")}
	if user := parsed.User.Username(); user != "" {
		parts = append(parts, "user="+user)
	}
	if password, set := parsed.User.Password(); set {
		parts = append(parts, "password="+password)
	}
	for name, values := range parsed.Query() {
		parts = append(parts, name+"="+values[0])
	}
	return strings.Join(parts, " ")
}

func TestPostgresQueryExecModeFollowsTheAddress(t *testing.T) {
	ctx := context.Background()
	base := testdb.PostgresDSN(t)
	separator := "?"
	if strings.Contains(base, "?") {
		separator = "&"
	}
	url := func(mode string) string {
		if mode == "" {
			return base
		}
		return base + separator + "default_query_exec_mode=" + mode
	}
	keywords := func(mode string) string {
		if mode == "" {
			return dataKeywordAddress(t, base)
		}
		return dataKeywordAddress(t, base) + " default_query_exec_mode = '" + mode + "'"
	}
	for mode, want := range map[string]pgx.QueryExecMode{
		"":                pgx.QueryExecModeExec,
		"exec":            pgx.QueryExecModeExec,
		"cache_statement": pgx.QueryExecModeCacheStatement,
		"cache_describe":  pgx.QueryExecModeCacheDescribe,
		"describe_exec":   pgx.QueryExecModeDescribeExec,
		"simple_protocol": pgx.QueryExecModeSimpleProtocol,
	} {
		for form, address := range map[string]string{"URL": url(mode), "key=value": keywords(mode)} {
			db, err := database.Open(ctx, database.DefaultConfig(address))
			if err != nil {
				t.Errorf("%s %q: %v", form, mode, err)
				continue
			}
			if got := db.Pool().Config().ConnConfig.DefaultQueryExecMode; got != want {
				t.Errorf("%s %q: mode = %v, want %v", form, mode, got, want)
			}
			_ = db.Close()
		}
	}
}

// The default mode reads text results. A timestamptz still arrives in local
// time, whatever the time zone of the session is.
func TestPostgresTimestampsAreLocalInTheDefaultMode(t *testing.T) {
	ctx := context.Background()
	address := testdb.PostgresDSN(t)
	separator := "?"
	if strings.Contains(address, "?") {
		separator = "&"
	}
	db, err := database.Open(ctx, database.DefaultConfig(address+separator+"timezone=Pacific/Chatham"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if mode := db.Pool().Config().ConnConfig.DefaultQueryExecMode; mode != pgx.QueryExecModeExec {
		t.Fatalf("mode = %v", mode)
	}
	const query = "SELECT '2026-06-01 12:00:00+00'::timestamptz, ARRAY['2026-06-01 12:00:00+00'::timestamptz]"
	want := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	var single time.Time
	var many []time.Time
	if err := db.Pool().QueryRow(ctx, query).Scan(&single, &many); err != nil {
		t.Fatal(err)
	}
	if len(many) != 1 {
		t.Fatalf("array = %v", many)
	}
	var throughBun time.Time
	if err := db.Bun().QueryRowContext(ctx, "SELECT '2026-06-01 12:00:00+00'::timestamptz").Scan(&throughBun); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]time.Time{"pool": single, "pool array": many[0], "bun": throughBun} {
		if !got.Equal(want) || got.Location() != time.Local {
			t.Errorf("%s: %v in %v, want the instant %v in time.Local", name, got, got.Location(), want)
		}
	}
}
