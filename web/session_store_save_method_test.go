package web_test

import (
	"context"
	"strings"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/web"
)

// turnValueSaver has SaveSession on its value.
type turnValueSaver struct{ *auth.BunStore }

func (turnValueSaver) SaveSession(context.Context, auth.StoredSession) error { return nil }

// turnPointerSaver has SaveSession on its pointer.
type turnPointerSaver struct{ *auth.BunStore }

func (*turnPointerSaver) SaveSession(context.Context, auth.StoredSession) error { return nil }

// turnOwnSaver is a store of an application's own that has every method of the
// interface and SaveSession besides.
type turnOwnSaver struct{ web.PersistentSessionStore }

func (turnOwnSaver) SaveSession(context.Context, auth.StoredSession) error { return nil }

// turnOtherSignature has a method of the name that is not the one the store
// had.
type turnOtherSignature struct{ *auth.BunStore }

func (turnOtherSignature) SaveSession(context.Context, string) error { return nil }

func TestAStoreWithASaveSessionMethodIsRefused(t *testing.T) {
	bun := auth.NewBunStore(testdb.SQLite(t, auth.App))
	for typeName, store := range map[string]web.PersistentSessionStore{
		"web_test.turnValueSaver":    turnValueSaver{bun},
		"*web_test.turnPointerSaver": &turnPointerSaver{bun},
		"web_test.turnOwnSaver":      turnOwnSaver{bun},
	} {
		adapted, err := web.NewSessionStore(store)
		if err == nil || adapted != nil {
			t.Errorf("NewSessionStore(%s) = %v, %v, want an error and no store", typeName, adapted, err)
			continue
		}
		for _, said := range []string{typeName + " ", "SaveSession", "CreateSession", "UpdateSession", "ExtendSession"} {
			if !strings.Contains(err.Error(), said) {
				t.Errorf("NewSessionStore(%s): the error does not say %q: %v", typeName, said, err)
			}
		}
	}
}

func TestAStoreWithoutASaveSessionMethodIsAccepted(t *testing.T) {
	bun := auth.NewBunStore(testdb.SQLite(t, auth.App))
	for name, store := range map[string]web.PersistentSessionStore{
		"the store of auth":                bun,
		"a wrapper of it":                  struct{ *auth.BunStore }{bun},
		"SaveSession of another signature": turnOtherSignature{bun},
	} {
		if _, err := web.NewSessionStore(store); err != nil {
			t.Errorf("%s: NewSessionStore: %v", name, err)
		}
	}
}
