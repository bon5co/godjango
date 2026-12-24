package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type resetLoginSettings struct{}

func (resetLoginSettings) Validate() error { return nil }

func resetLoginDB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(t.TempDir(), "app.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(resetLoginSettings{}, auth.App)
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

func TestLoginInvalidatesOutstandingResetTokens(t *testing.T) {
	ctx := context.Background()
	db := resetLoginDB(t)
	// The built-in login/signup/reset routes over the real Manager and BunStore.
	server := newSignupRealServer(t, db)
	manager := auth.NewManager(auth.NewBunStore(db), auth.NewPasswordHasher())
	password := "long-enough-1"
	created, err := manager.CreateUser(ctx, auth.CreateUserOptions{Username: "alice", Password: &password})
	if err != nil {
		t.Fatal(err)
	}
	user, err := manager.UserByID(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	tokens := auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour}
	token, err := tokens.Make(user)
	if err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	csrf := signupCSRFToken(t, client, server.URL+"/accounts/login/")
	response := signupPostForm(t, client, server.URL+"/accounts/login/", url.Values{
		"username": {"alice"}, "password": {password}, "csrf_token": {csrf},
	})
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther {
		t.Fatalf("login = %d", response.StatusCode)
	}
	user, err = manager.UserByID(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if user.LastLogin == nil {
		t.Error("auth_users.last_login is still NULL after a successful login")
	}
	if tokens.Check(user, token) {
		t.Error("the reset token issued before the login is still accepted")
	}
}
