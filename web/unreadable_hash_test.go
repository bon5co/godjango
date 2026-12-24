package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type unreadableSettings struct{}

func (unreadableSettings) Validate() error { return nil }

func unreadableDB(t *testing.T) *database.DB {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig("sqlite:"+filepath.Join(t.TempDir(), "app.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(unreadableSettings{}, auth.App)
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

func TestUnreadableHashLooksLikeAWrongPassword(t *testing.T) {
	ctx := context.Background()
	db := unreadableDB(t)
	server := newSignupRealServer(t, db)
	store := auth.NewBunStore(db)
	// A user row brought over from Django with a non-PBKDF2 hasher.
	if err := store.InsertUser(ctx, &auth.User{
		Username: "imported", IsActive: true, PasswordHash: "argon2$argon2id$v=19$m=102400,t=2,p=8$c2FsdA$aGFzaA",
	}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"no-such-user", "imported"} {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: jar}
		csrf := signupCSRFToken(t, client, server.URL+"/accounts/login/")
		response := signupPostForm(t, client, server.URL+"/accounts/login/", url.Values{
			"username": {name}, "password": {"guess"}, "csrf_token": {csrf},
		})
		response.Body.Close()
		if response.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("login as %s = %d, want 422", name, response.StatusCode)
		}
	}
}
