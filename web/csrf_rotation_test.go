package web

import (
	"bytes"
	"net/url"
	"testing"

	"github.com/bon5co/godjango/auth"
)

func rotationSecret(t *testing.T, fixture *authHTTPFixture) []byte {
	t.Helper()
	cookie := namedCookie(t, fixture.client.Jar.Cookies(mustURL(t, fixture.server.URL)), "godjango_csrf")
	secret, ok := unmaskCSRF(cookie.Value)
	if !ok {
		t.Fatal("unreadable CSRF cookie")
	}
	return secret
}

func TestLogoutRotatesTheCSRFSecret(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	fixture.login(t)
	token := fixture.csrfToken(t, "/")
	before := rotationSecret(t, fixture)
	fixture.postForm(t, "/accounts/logout/", url.Values{"csrf_token": {token}}).Body.Close()
	if bytes.Equal(before, rotationSecret(t, fixture)) {
		t.Error("CSRF secret unchanged by logout")
		response := fixture.postForm(t, "/accounts/login/", url.Values{
			"username": {"alice"}, "password": {"correct"}, "csrf_token": {token},
		})
		response.Body.Close()
		t.Errorf("a token issued before logout is still accepted afterwards: POST = %d", response.StatusCode)
	}
}

func TestUserSwitchRotatesTheCSRFSecret(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	fixture.backend.users["bob"] = &auth.User{ID: "user-2", Username: "bob", PasswordHash: "encoded-bob", IsActive: true}
	fixture.backend.passwords["bob"] = "bob"
	fixture.login(t) // alice
	token := fixture.csrfToken(t, "/accounts/login/")
	before := rotationSecret(t, fixture)
	response := fixture.postForm(t, "/accounts/login/", url.Values{
		"username": {"bob"}, "password": {"bob"}, "csrf_token": {token},
	})
	response.Body.Close()
	if response.StatusCode != 303 {
		t.Fatalf("login as bob = %d", response.StatusCode)
	}
	if bytes.Equal(before, rotationSecret(t, fixture)) {
		t.Error("alice's CSRF secret is still the secret of bob's session")
	}
}
