package web_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/project"
	"github.com/bon5co/godjango/web"
	"github.com/go-chi/chi/v5"
	"github.com/uptrace/bun"
)

type turnSiteSettings struct{}

func (turnSiteSettings) Validate() error { return nil }

// A one-time sign-in link consumes its token and signs in, atomically. With the
// database/RunInTx of the framework and the Login of RuntimeServices this must
// answer; on SQLite it must not wait for the connection its own transaction holds.
func TestRuntimeLoginInsideATransactionOnSQLiteAnswers(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	address := "sqlite:" + filepath.Join(t.TempDir(), "site.sqlite")
	seed, err := database.Open(ctx, database.DefaultSQLiteConfig(address))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Bun().ExecContext(ctx, "CREATE TABLE auth_users (id text PRIMARY KEY, username text NOT NULL UNIQUE, email text NOT NULL, password_hash text NOT NULL, is_staff boolean NOT NULL DEFAULT false, is_active boolean NOT NULL DEFAULT true, is_superuser boolean NOT NULL DEFAULT false, last_login timestamp, date_joined timestamp NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Bun().ExecContext(ctx, "CREATE TABLE auth_sessions (session_key text PRIMARY KEY, data blob NOT NULL, expires_at timestamp NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	user := &auth.User{Username: "alice", PasswordHash: "!", IsActive: true, DateJoined: time.Now().UTC()}
	if err := auth.NewBunStore(seed).InsertUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}
	configured, err := project.New(turnSiteSettings{}, auth.App)
	if err != nil {
		t.Fatal(err)
	}
	site := web.Site{
		Project:  configured,
		Database: database.DefaultSQLiteConfig(address),
		Secret:   "0123456789abcdef",
		Sessions: web.SessionConfig{CookieName: "session", Lifetime: time.Hour},
		CSRF:     web.CSRFConfig{CookieName: "csrf"},
		Middleware: func(services web.SiteServices) []web.Middleware {
			return []web.Middleware{services.Sessions.Middleware}
		},
		SendReset: func(context.Context, web.ResetMessage) error { return nil },
		Routes: func(router chi.Router, services web.RuntimeServices) error {
			router.Get("/magic", func(response http.ResponseWriter, request *http.Request) {
				err := database.RunInTx(request.Context(), services.Database, func(context.Context, bun.Tx) error {
					return services.Login(request, user)
				})
				if err != nil {
					http.Error(response, err.Error(), http.StatusInternalServerError)
					return
				}
				response.WriteHeader(http.StatusNoContent)
			})
			return nil
		},
		Timeouts: web.Timeouts{Shutdown: time.Second},
	}
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- site.Run(ctx, []string{"127.0.0.1:0"}, writer) }()
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(line, "Listening on ")), "/")
	client := &http.Client{Timeout: 8 * time.Second}
	started := time.Now()
	response, err := client.Get(base + "/magic")
	if err != nil {
		t.Fatalf("GET /magic had no answer after %s: %v", time.Since(started).Round(time.Second), err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("GET /magic = %d %s", response.StatusCode, body)
	}
	stop()
	<-done
}
