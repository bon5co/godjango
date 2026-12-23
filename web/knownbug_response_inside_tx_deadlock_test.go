//go:build integration

package web_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/internal/testdb"
	"github.com/bon5co/godjango/web"
	"github.com/uptrace/bun"
)

// The session middleware saves the session on the first byte of the response,
// with the pool. A handler still inside database.RunInTx holds a connection, so
// with none left the save waits for the transaction and the transaction waits
// for the save. Source: invariant, no deadlock; Django's SessionMiddleware
// saves after the view and its atomic block have finished.
//
// Session settings are the generated project's (Secure off, as with DEBUG).
func TestIssue48ResponseWrittenInsideRunInTxDoesNotDeadlock(t *testing.T) {
	knownbug.Expect(t, 48, "requests never got their response")
	sqlite := func() *database.DB { return testdb.SQLite(t, auth.App) }
	postgres := func() *database.DB { return testdb.Postgres(t, auth.App) }
	for name, setup := range map[string]struct {
		open     func() *database.DB
		requests int    // as many as the default pool holds
		path     string // /save writes inside RunInTx, /stream while iterating rows
	}{
		"sqlite transaction":   {sqlite, 1, "/save"},
		"sqlite open rows":     {sqlite, 1, "/stream"},
		"postgres transaction": {postgres, 25, "/save"},
		"postgres open rows":   {postgres, 25, "/stream"},
	} {
		t.Run(name, func(t *testing.T) {
			db := setup.open()
			sessionStore, err := web.NewSessionStore(auth.NewBunStore(db))
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := web.NewSessions(web.SessionConfig{
				CookieName:  "godjango_session",
				Lifetime:    24 * time.Hour,
				IdleTimeout: 30 * time.Minute,
			}, sessionStore)
			if err != nil {
				t.Fatal(err)
			}
			var inside sync.WaitGroup
			inside.Add(setup.requests)
			mux := http.NewServeMux()
			mux.HandleFunc("/visit", func(w http.ResponseWriter, r *http.Request) {
				web.SessionFromRequest(r).Put("seen", "yes")
				_, _ = io.WriteString(w, "ok")
			})
			mux.HandleFunc("/save", func(w http.ResponseWriter, r *http.Request) {
				_ = database.RunInTx(r.Context(), db, func(ctx context.Context, tx bun.Tx) error {
					if _, err := tx.ExecContext(ctx, "SELECT 1"); err != nil {
						return err
					}
					inside.Done()
					inside.Wait() // every pool connection is now in a transaction
					_, err := io.WriteString(w, "saved")
					return err
				})
			})
			mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
				rows, err := db.Bun().QueryContext(r.Context(), "SELECT 1 UNION ALL SELECT 2")
				if err != nil {
					return
				}
				defer rows.Close()
				for first := true; rows.Next(); first = false {
					if first {
						inside.Done()
						inside.Wait() // every pool connection now has a result set open
					}
					_, _ = io.WriteString(w, "row\n")
				}
			})
			server := httptest.NewServer(sessions.Middleware(mux))
			defer server.Close()
			visitor := func(timeout time.Duration) *http.Client {
				jar, err := cookiejar.New(nil)
				if err != nil {
					t.Fatal(err)
				}
				client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
				response, err := client.Get(server.URL + "/visit")
				if err != nil {
					t.Fatal(err)
				}
				_ = response.Body.Close()
				client.Timeout = timeout
				return client
			}
			get := func(client *http.Client, path string) (string, error) {
				response, err := client.Get(server.URL + path)
				if err != nil {
					return "", err
				}
				defer response.Body.Close()
				body, err := io.ReadAll(response.Body)
				return response.Status + " " + string(body), err
			}
			clients := make([]*http.Client, setup.requests)
			for i := range clients {
				clients[i] = visitor(8 * time.Second)
			}
			bystander := visitor(3 * time.Second)

			results := make(chan error, setup.requests)
			for _, client := range clients {
				go func() {
					body, err := get(client, setup.path)
					if err == nil && !strings.HasPrefix(body, "200") {
						err = errors.New(body)
					}
					results <- err
				}()
			}
			inside.Wait()
			status, err := get(bystander, "/visit")
			t.Logf("another visitor meanwhile: %q %v", status, err)

			failed := 0
			var first error
			for range clients {
				if err := <-results; err != nil {
					failed++
					first = err
				}
			}
			if failed > 0 {
				t.Errorf("%d of %d requests never got their response: %v", failed, setup.requests, first)
			}
			bystander.Timeout = 10 * time.Second
			status, err = get(bystander, "/visit")
			t.Logf("after the stuck clients gave up: %q %v", status, err)
		})
	}
}
