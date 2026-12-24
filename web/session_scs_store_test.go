package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"
	"github.com/alexedwards/scs/v2/memstore"
	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
)

// sessRecording records what reaches a memstore.
type sessRecording struct {
	memory    *memstore.MemStore
	calls     []string
	committed []byte
	expiry    time.Time
}

func (store *sessRecording) Find(key string) ([]byte, bool, error) {
	store.calls = append(store.calls, "find")
	return store.memory.Find(key)
}

func (store *sessRecording) Commit(key string, data []byte, expiry time.Time) error {
	store.calls = append(store.calls, "commit")
	store.committed, store.expiry = data, expiry
	return store.memory.Commit(key, data, expiry)
}

func (store *sessRecording) Delete(key string) error {
	store.calls = append(store.calls, "delete")
	return store.memory.Delete(key)
}

func (store *sessRecording) taken() []string {
	calls := slices.Clone(store.calls)
	store.calls = nil
	return calls
}

// sessContextual is sessRecording with the context methods of SCS.
type sessContextual struct {
	*sessRecording
	deadlines []bool
}

func (store *sessContextual) FindCtx(_ context.Context, key string) ([]byte, bool, error) {
	return store.Find(key)
}

func (store *sessContextual) CommitCtx(ctx context.Context, key string, data []byte, expiry time.Time) error {
	_, ok := ctx.Deadline()
	store.deadlines = append(store.deadlines, ok)
	return store.Commit(key, data, expiry)
}

func (store *sessContextual) DeleteCtx(ctx context.Context, key string) error {
	_, ok := ctx.Deadline()
	store.deadlines = append(store.deadlines, ok)
	return store.Delete(key)
}

func TestSessionWithAnotherStoreLooksBeforeItWrites(t *testing.T) {
	for name, withContext := range map[string]bool{"without context methods": false, "with context methods": true} {
		t.Run(name, func(t *testing.T) {
			recording := &sessRecording{memory: memstore.NewWithCleanupInterval(0)}
			contextual := &sessContextual{sessRecording: recording}
			var store scs.Store = recording
			if withContext {
				store = contextual
			}
			sessions := sessNew(t, sessConfig(), store)
			cookie := sessStored(t, sessions)
			if got := recording.taken(); !slices.Equal(got, []string{"commit"}) {
				t.Errorf("calls of a new session = %v", got)
			}
			all, err := recording.memory.All()
			if err != nil {
				t.Fatal(err)
			}
			if len(all) != 1 {
				t.Fatalf("sessions = %d", len(all))
			}
			var key string
			var other []byte

			for _, step := range []struct {
				name  string
				act   func(auth.Session)
				calls []string
			}{
				{"a change", func(s auth.Session) { s.Put("cart", "lamp") }, []string{"find", "find", "commit"}},
				{"a new token", func(s auth.Session) { _ = s.Cycle() }, []string{"find", "find", "delete", "commit"}},
			} {
				response := sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) { step.act(SessionFromRequest(r)) }, cookie)
				if got := recording.taken(); !slices.Equal(got, step.calls) {
					t.Errorf("%s: calls = %v, want %v", step.name, got, step.calls)
				}
				if cookies := sessCookies(response); len(cookies) == 1 {
					cookie = cookies[0]
				}
			}

			// Unchanged: the data the store holds then is committed again, not
			// the data the request loaded.
			all, err = recording.memory.All()
			if err != nil {
				t.Fatal(err)
			}
			for key = range all {
			}
			before := time.Now()
			sessHandle(sessions, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "page")
				other, err = sessions.manager.Codec.Encode(time.Now().Add(time.Hour), map[string]any{"cart": "map"})
				if err != nil {
					t.Fatal(err)
				}
				if err := recording.memory.Commit(key, other, time.Now().Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}, cookie)
			if got := recording.taken(); !slices.Equal(got, []string{"find", "find", "commit"}) {
				t.Errorf("calls of an unchanged request = %v", got)
			}
			if !slices.Equal(recording.committed, other) {
				t.Error("the data of another request was overwritten")
			}
			if recording.expiry.Before(before.Add(30*time.Minute).Add(-time.Millisecond)) || recording.expiry.After(time.Now().Add(30*time.Minute)) {
				t.Errorf("expiry = %v", recording.expiry)
			}

			// A flush deletes the stored session.
			response := sessHandle(sessions, func(_ http.ResponseWriter, r *http.Request) { _ = SessionFromRequest(r).Flush() }, cookie)
			if got := recording.taken(); !slices.Equal(got, []string{"find", "find", "delete"}) {
				t.Errorf("calls of a flush = %v", got)
			}
			if len(sessCookies(response)) != 1 || sessCookies(response)[0].MaxAge >= 0 {
				t.Errorf("cookies = %v", sessCookies(response))
			}
			if withContext && (len(contextual.deadlines) == 0 || slices.Contains(contextual.deadlines, false)) {
				t.Errorf("writes with a deadline = %v", contextual.deadlines)
			}
		})
	}
}

func TestSessionStoreCreatesUpdatesAndExtends(t *testing.T) {
	sessEachDatabase(t, func(t *testing.T, db *database.DB) {
		ctx := context.Background()
		counting := sessNewCounting(db)
		store := sessPersistent(t, counting)
		later := time.Now().Add(time.Hour)

		// A session that is not stored cannot be updated or extended.
		if err := store.UpdateCtx(ctx, "k", []byte("one"), later); !errors.Is(err, auth.ErrSessionNotFound) {
			t.Errorf("UpdateCtx of a missing session = %v", err)
		}
		if err := store.ExtendCtx(ctx, "k", later); !errors.Is(err, auth.ErrSessionNotFound) {
			t.Errorf("ExtendCtx of a missing session = %v", err)
		}
		if err := store.DeleteCtx(ctx, "k"); err != nil {
			t.Errorf("DeleteCtx of a missing session = %v", err)
		}
		if sessRowCount(t, db) != 0 {
			t.Fatal("a session was created")
		}

		if err := store.CreateCtx(ctx, "k", []byte("one"), later); err != nil {
			t.Fatal(err)
		}
		if err := store.CreateCtx(ctx, "k", []byte("two"), later); err == nil {
			t.Error("CreateCtx of a stored session succeeded")
		}
		if err := store.UpdateCtx(ctx, "k", []byte("two"), later); err != nil {
			t.Error(err)
		}
		soon := time.Now().Add(time.Minute).UTC().Truncate(time.Millisecond)
		if err := store.ExtendCtx(ctx, "k", soon); err != nil {
			t.Error(err)
		}
		row := sessRow(t, counting.BunStore, db)
		if string(row.Data) != "two" || !row.ExpiresAt.Equal(soon) {
			t.Errorf("row = %q until %v, want two until %v", row.Data, row.ExpiresAt, soon)
		}
		counting.taken()

		// CommitCtx updates what exists and creates the rest.
		if err := store.CommitCtx(ctx, "k", []byte("three"), later); err != nil {
			t.Fatal(err)
		}
		if got := counting.taken(); !slices.Equal(got, []string{"update"}) {
			t.Errorf("CommitCtx of a stored session called %v", got)
		}
		if err := store.CommitCtx(ctx, "other", []byte("new"), later); err != nil {
			t.Fatal(err)
		}
		if got := counting.taken(); !slices.Equal(got, []string{"update", "create"}) {
			t.Errorf("CommitCtx of a new session called %v", got)
		}
		if sessRowCount(t, db) != 2 {
			t.Errorf("rows = %d", sessRowCount(t, db))
		}

		// Another commit of the same token can create the row in between.
		counting.taken()
		raced := sessPersistent(t, sessRaced{counting})
		if err := raced.CommitCtx(ctx, "raced", []byte("mine"), later); err != nil {
			t.Fatal(err)
		}
		if got := counting.taken(); !slices.Equal(got, []string{"update", "create", "update"}) {
			t.Errorf("CommitCtx of a token committed meanwhile called %v", got)
		}
		if stored, err := counting.BunStore.StoredSession(ctx, "raced"); err != nil || string(stored.Data) != "mine" {
			t.Errorf("stored = %q, %v", stored.Data, err)
		}
		if _, err := db.Bun().ExecContext(ctx, "DELETE FROM auth_sessions WHERE session_key = 'raced'"); err != nil {
			t.Fatal(err)
		}

		// A failure is not taken for a missing session.
		counting.fail["update"] = errors.New("database is down")
		if err := store.CommitCtx(ctx, "third", nil, later); err == nil || sessRowCount(t, db) != 2 {
			t.Errorf("CommitCtx with a failing update = %v, rows %d", err, sessRowCount(t, db))
		}
	})
}

// sessRaced creates the session itself just before it is asked to.
type sessRaced struct{ *sessCounting }

func (store sessRaced) CreateSession(ctx context.Context, session auth.StoredSession) error {
	theirs := session
	theirs.Data = []byte("theirs")
	if err := store.BunStore.CreateSession(ctx, theirs); err != nil {
		return err
	}
	return store.sessCounting.CreateSession(ctx, session)
}
