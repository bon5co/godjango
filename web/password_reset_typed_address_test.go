package web

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/bon5co/godjango/auth"
)

// lateResetBackend records the addresses it was asked for.
type lateResetBackend struct {
	*auth.Manager
	asked []string
}

func (backend *lateResetBackend) UsersByEmail(ctx context.Context, email string) ([]*auth.User, error) {
	backend.asked = append(backend.asked, email)
	return backend.Manager.UsersByEmail(ctx, email)
}

// The reset page hands over the address as it was typed, without the spaces
// around it, so an address is found by its own spelling.
func TestPasswordResetFindsAnAddressAsItWasTyped(t *testing.T) {
	ctx := context.Background()
	store := auth.NewBunStore(resetCaseDatabase(t))
	hasher := auth.NewPasswordHasher()
	password := "long-enough-1"
	imported := &auth.User{Username: "info", Email: "info@BÜCHER.example", IsActive: true, DateJoined: time.Now()}
	if err := imported.SetPassword(hasher, &password); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertUser(ctx, imported); err != nil {
		t.Fatal(err)
	}
	backend := &lateResetBackend{Manager: auth.NewManager(store, hasher)}
	if _, err := backend.CreateUser(ctx, auth.CreateUserOptions{
		Username: "anna", Email: "anna@BÜCHER.example", Password: &password,
	}); err != nil {
		t.Fatal(err)
	}
	var sent []string
	handlers, err := NewAuthHandlers(AuthHandlerConfig{
		Backend:       backend,
		SessionSecret: []byte("session-secret"),
		ResetTokens:   auth.ResetTokenGenerator{Secret: []byte("reset-secret"), Timeout: time.Hour},
		SendReset: func(_ context.Context, message ResetMessage) error {
			sent = append(sent, message.User.Username)
			return nil
		},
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
	for _, test := range []struct{ typed, asked, sent string }{
		{"  info@BÜCHER.example ", "info@BÜCHER.example", "info"},
		{"Anna@BÜCHER.Example", "Anna@BÜCHER.Example", "anna"},
	} {
		backend.asked, sent = nil, nil
		response, err := client.PostForm(server.URL+"/accounts/password-reset/", url.Values{"email": {test.typed}})
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if !slices.Equal(backend.asked, []string{test.asked}) || !slices.Equal(sent, []string{test.sent}) {
			t.Errorf("%q: status %d, asked for %q, sent to %q", test.typed, response.StatusCode, backend.asked, sent)
		}
	}
}
