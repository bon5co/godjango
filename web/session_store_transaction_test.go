package web

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/migrations"
	"github.com/bon5co/godjango/project"
)

type sessionTransactionSettings struct{}

func (sessionTransactionSettings) Validate() error { return nil }

// plainSessionStore is a persistent store that cannot open a transaction: the
// SessionStore writes to it directly.
type plainSessionStore struct {
	saved   []auth.StoredSession
	deleted []string
	stored  map[string]auth.StoredSession
}

func (store *plainSessionStore) CreateSession(_ context.Context, session auth.StoredSession) error {
	store.saved = append(store.saved, session)
	store.stored[session.Key] = session
	return nil
}

func (store *plainSessionStore) UpdateSession(ctx context.Context, session auth.StoredSession) error {
	if _, ok := store.stored[session.Key]; !ok {
		return auth.ErrSessionNotFound
	}
	return store.CreateSession(ctx, session)
}

func (store *plainSessionStore) ExtendSession(_ context.Context, key string, expiresAt time.Time) error {
	session, ok := store.stored[key]
	if !ok {
		return auth.ErrSessionNotFound
	}
	session.ExpiresAt = expiresAt
	store.stored[key] = session
	return nil
}

func (store *plainSessionStore) StoredSession(_ context.Context, key string) (auth.StoredSession, error) {
	session, ok := store.stored[key]
	if !ok {
		return auth.StoredSession{}, auth.ErrSessionNotFound
	}
	return session, nil
}

func (store *plainSessionStore) DeleteSession(_ context.Context, key string) error {
	store.deleted = append(store.deleted, key)
	delete(store.stored, key)
	return nil
}

func TestSessionStoreWritesStraightToAPersistentStoreThatHasNoTransactions(t *testing.T) {
	ctx := context.Background()
	plain := &plainSessionStore{stored: map[string]auth.StoredSession{}}
	store, err := NewSessionStore(plain)
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := store.CommitCtx(ctx, "live", []byte("data"), future); err != nil {
		t.Fatal(err)
	}
	if len(plain.saved) != 1 || plain.saved[0].Key != "live" || string(plain.saved[0].Data) != "data" {
		t.Fatalf("saved = %+v, want one save of live/data", plain.saved)
	}
	if data, found, err := store.FindCtx(ctx, "live"); err != nil || !found || string(data) != "data" {
		t.Fatalf("find live = %q %v %v", data, found, err)
	}
	if err := store.CommitCtx(ctx, "stale", []byte("old"), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.FindCtx(ctx, "stale"); err != nil || found {
		t.Fatalf("find of an expired session = found %v err %v, want not found", found, err)
	}
	if len(plain.deleted) != 1 || plain.deleted[0] != "stale" {
		t.Fatalf("deleted = %v, want the expired session only", plain.deleted)
	}
	if err := store.DeleteCtx(ctx, "live"); err != nil {
		t.Fatal(err)
	}
	if len(plain.deleted) != 2 || plain.deleted[1] != "live" {
		t.Fatalf("deleted = %v, want live deleted too", plain.deleted)
	}
}

func TestSessionStoreRoundTripThroughTheTransactionOnSQLite(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, database.DefaultSQLiteConfig(
		"sqlite:"+filepath.Join(t.TempDir(), "session.sqlite"),
	))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	configured, err := project.New(sessionTransactionSettings{}, auth.App)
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
	store, err := NewSessionStore(auth.NewBunStore(db))
	if err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)

	if err := store.CommitCtx(ctx, "k", []byte("one"), future); err != nil {
		t.Fatal(err)
	}
	if err := store.CommitCtx(ctx, "k", []byte("two"), future); err != nil {
		t.Fatalf("saving the same session twice: %v", err)
	}
	if data, found, err := store.FindCtx(ctx, "k"); err != nil || !found || string(data) != "two" {
		t.Fatalf("find after the second save = %q %v %v, want two", data, found, err)
	}
	if err := store.DeleteCtx(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.FindCtx(ctx, "k"); err != nil || found {
		t.Fatalf("find after delete = found %v err %v, want not found", found, err)
	}
	if err := store.DeleteCtx(ctx, "k"); err != nil {
		t.Fatalf("deleting a session that is already gone: %v", err)
	}

	if err := store.CommitCtx(ctx, "expired", []byte("old"), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.FindCtx(ctx, "expired"); err != nil || found {
		t.Fatalf("find of an expired session = found %v err %v, want not found", found, err)
	}
	var remaining int
	if err := db.Bun().NewRaw("SELECT count(*) FROM auth_sessions").Scan(ctx, &remaining); err != nil || remaining != 0 {
		t.Fatalf("auth_sessions rows = %d err %v, want the expired one deleted", remaining, err)
	}
}
