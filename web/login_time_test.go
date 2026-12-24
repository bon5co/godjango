package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bon5co/godjango/auth"
	"github.com/go-chi/chi/v5"
)

// foldClockPast waits until the clock shows a later microsecond than at.
func foldClockPast(at time.Time) {
	for !time.Now().UTC().Truncate(time.Microsecond).After(at) {
	}
}

func TestLoginDecidesTheTimeOfTheLoginThatIsStored(t *testing.T) {
	for dialect, migrated := range siteMigrated() {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			tokens := auth.ResetTokenGenerator{Secret: []byte("confirm-address"), Timeout: time.Hour}
			var before, between, after string
			var second time.Time
			var services RuntimeServices
			site := siteOf(t, migrated(t))
			site.Routes = func(router chi.Router, given RuntimeServices) error {
				services = given
				router.Get("/arrive", func(response http.ResponseWriter, request *http.Request) {
					err := func() error {
						user, err := given.AuthStore.UserByUsername(request.Context(), "alice")
						if err != nil {
							return err
						}
						if before, err = tokens.Make(user); err != nil {
							return err
						}
						called := time.Now().UTC().Truncate(time.Microsecond)
						if err := given.Login(request, user); err != nil {
							return err
						}
						if user.LastLogin == nil {
							t.Error("Login returns without the time of the login")
							return nil
						}
						first := *user.LastLogin
						if first.Before(called) || first.After(time.Now()) || first.Nanosecond()%1000 != 0 {
							t.Errorf("last login %v of a call at %v, want its time in microseconds", first, called)
						}
						if between, err = tokens.Make(user); err != nil {
							return err
						}
						foldClockPast(first)
						if err := given.Login(request, user); err != nil {
							return err
						}
						second = *user.LastLogin
						if !second.After(first) {
							t.Errorf("the second Login leaves %v, the first %v", second, first)
						}
						after, err = tokens.Make(user)
						// The save that follows writes the time of the call, not its own.
						foldClockPast(second)
						return err
					}()
					if err != nil {
						http.Error(response, err.Error(), http.StatusTeapot)
						return
					}
					response.WriteHeader(http.StatusNoContent)
				})
				return nil
			}
			server := siteStart(t, site, "127.0.0.1:0")
			created, err := services.Users.CreateUser(ctx, auth.CreateUserOptions{Username: "alice"})
			if err != nil {
				t.Fatal(err)
			}
			// An earlier sign-in, so that there is an old last login to sign over.
			if err := services.Users.RecordLogin(ctx, created); err != nil {
				t.Fatal(err)
			}
			foldClockPast(*created.LastLogin)
			response, body := siteGet(t, siteVisitor(t), server.base+"/arrive")
			if response.StatusCode != http.StatusNoContent {
				t.Fatalf("GET /arrive = %d %q", response.StatusCode, body)
			}
			stored, err := services.AuthStore.UserByUsername(ctx, "alice")
			if err != nil {
				t.Fatal(err)
			}
			if stored.LastLogin == nil || !stored.LastLogin.Equal(second) {
				t.Errorf("stored last login %v, want %v of the last Login", stored.LastLogin, second)
			}
			if !tokens.Check(stored, after) {
				t.Error("a token made after the last Login is refused")
			}
			if tokens.Check(stored, before) {
				t.Error("a token made before Login is accepted")
			}
			if tokens.Check(stored, between) {
				t.Error("a token made before the second Login is accepted")
			}
		})
	}
}

// A session of another implementation has the login recorded at once. The user
// holds the time that was recorded, and keeps what it had when nobody was
// signed in.
func TestLoginOnAForeignSessionLeavesTheUserWithTheRecordedTime(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	earlier := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	user := &auth.User{ID: "0d6f1a3c-7a3e-4a53-9a5e-6f0a1c2b3d41", PasswordHash: "!", LastLogin: &earlier}
	session := turnForeignSession{values: map[string]string{}, did: new([]string)}
	var recorded time.Time
	var fail error
	record := func(_ context.Context, _ *auth.User, at time.Time) error {
		recorded = at
		return fail
	}

	fail = errors.New("down")
	if err := loginRequest(request, session, user, turnSecret, record); !errors.Is(err, fail) {
		t.Fatalf("Login = %v, want the error of the record", err)
	}
	if err := loginRequest(request, nil, user, turnSecret, record); !errors.Is(err, errNoSession) {
		t.Fatalf("Login without a session = %v", err)
	}
	if user.LastLogin == nil || !user.LastLogin.Equal(earlier) {
		t.Errorf("last login %v after two refused logins, want %v", user.LastLogin, earlier)
	}

	fail = nil
	if err := loginRequest(request, session, user, turnSecret, record); err != nil {
		t.Fatal(err)
	}
	if user.LastLogin == nil || !user.LastLogin.Equal(recorded) || !recorded.After(earlier) {
		t.Errorf("last login %v, recorded %v", user.LastLogin, recorded)
	}
}
