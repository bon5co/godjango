package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/go-chi/chi/v5"
	"net/http/httptest"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type issue54Settings struct{}

func (issue54Settings) Validate() error { return nil }

func issue54DB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(t.TempDir(), "app.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(issue54Settings{}, auth.App)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := migrations.CollectForDialect(configured, db.Dialect())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := migrations.NewRunner(db, catalog, migrations.DefaultRunnerConfig())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestIssue54PasswordResetMatchesEmailCaseInsensitively(t *testing.T) {
	knownbug.Expect(t, 54, "reset messages sent = 0, want 1")
	ctx := context.Background()
	store := auth.NewBunStore(issue54DB(t))
	manager := auth.NewManager(store, auth.NewPasswordHasher())
	password := "long-enough-1"
	if _, err := manager.CreateUser(ctx, auth.CreateUserOptions{
		Username: "alice", Email: "Alice.Smith@example.com", Password: &password,
	}); err != nil {
		t.Fatal(err)
	}
	sent := 0
	handlers, err := NewAuthHandlers(AuthHandlerConfig{
		Backend:       manager,
		SessionSecret: []byte("session-secret"),
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour},
		SendReset:     func(context.Context, ResetMessage) error { sent++; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	handlers.Routes(router)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.PostForm(server.URL+"/accounts/password-reset/", url.Values{"email": {"alice.smith@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if sent != 1 {
		t.Errorf("status %d, reset messages sent = %d, want 1", response.StatusCode, sent)
	}
}
