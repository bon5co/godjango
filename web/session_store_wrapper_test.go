// Destination: web/R3F1_session_store_wrapper_test.go, package web (no build tag; SQLite).
//
// Finding R3-F1: web.SessionStore.write (web/session_store.go:70-78) type-asserts
// the PersistentSessionStore it was given to sessionTransactor and, when the
// assertion holds, runs the write on a bare *auth.BunStore handed out by
// BunStore.RunInTx instead of on the store it was given. A PersistentSessionStore
// that embeds *auth.BunStore and overrides SaveSession / StoredSession /
// DeleteSession (the exported interface is the extension point: encrypt the
// session data, audit it, count it) also has RunInTx promoted from the embedded
// store, so the assertion holds and the SessionStore silently stops calling the
// wrapper's methods. Before round 2 SessionStore.CommitCtx called
// store.store.SaveSession, i.e. the wrapper.
//
// Run (from the checkout root, at 44591f0c89f0897c1e99c74ae20966a148edaa50):
//
//	go test -count=1 -run 'TestR3F1' -v ./web/
//	rm web/R3F1_session_store_wrapper_test.go
package web

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type r3f1Settings struct{}

func (r3f1Settings) Validate() error { return nil }

// r3f1Sealing is a PersistentSessionStore that seals the session data: it
// prefixes what it saves and strips the prefix on read, and counts its calls.
type r3f1Sealing struct {
	*auth.BunStore
	creates, updates, extends, finds, deletes int
}

var r3f1Prefix = []byte("sealed:")

func (store *r3f1Sealing) CreateSession(ctx context.Context, session auth.StoredSession) error {
	store.creates++
	session.Data = append(append([]byte(nil), r3f1Prefix...), session.Data...)
	return store.BunStore.CreateSession(ctx, session)
}

func (store *r3f1Sealing) UpdateSession(ctx context.Context, session auth.StoredSession) error {
	store.updates++
	session.Data = append(append([]byte(nil), r3f1Prefix...), session.Data...)
	return store.BunStore.UpdateSession(ctx, session)
}

func (store *r3f1Sealing) ExtendSession(ctx context.Context, key string, expiresAt time.Time) error {
	store.extends++
	return store.BunStore.ExtendSession(ctx, key, expiresAt)
}

func (store *r3f1Sealing) StoredSession(ctx context.Context, key string) (auth.StoredSession, error) {
	store.finds++
	session, err := store.BunStore.StoredSession(ctx, key)
	if err != nil {
		return session, err
	}
	session.Data = bytes.TrimPrefix(session.Data, r3f1Prefix)
	return session, nil
}

func (store *r3f1Sealing) DeleteSession(ctx context.Context, key string) error {
	store.deletes++
	return store.BunStore.DeleteSession(ctx, key)
}

func TestR3F1SessionStoreCallsTheWritesOfAWrappedPersistentStore(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig(
		"sqlite:"+filepath.Join(t.TempDir(), "r3f1.sqlite"),
	))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(r3f1Settings{}, auth.App)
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

	wrapped := &r3f1Sealing{BunStore: auth.NewBunStore(db)}
	var persistent PersistentSessionStore = wrapped
	store, err := NewSessionStore(persistent)
	if err != nil {
		t.Fatal(err)
	}

	if err := store.CommitCtx(ctx, "k", []byte("secret"), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if wrapped.creates != 1 {
		t.Errorf("the wrapper's CreateSession was called %d times by SessionStore.CommitCtx, want 1: the write went around it", wrapped.creates)
	}
	var raw []byte
	if err := db.Bun().NewRaw("SELECT data FROM auth_sessions WHERE session_key = 'k'").Scan(ctx, &raw); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, r3f1Prefix) {
		t.Errorf("stored session data = %q, want it sealed by the wrapper (prefix %q): the plaintext reached the database", raw, r3f1Prefix)
	}
	if data, found, err := store.FindCtx(ctx, "k"); err != nil || !found || string(data) != "secret" {
		t.Errorf("FindCtx through the wrapper = %q found=%v err=%v, want \"secret\"", data, found, err)
	}

	if err := store.DeleteCtx(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if wrapped.deletes != 1 {
		t.Errorf("the wrapper's DeleteSession was called %d times by SessionStore.DeleteCtx, want 1: the delete went around it", wrapped.deletes)
	}
}
