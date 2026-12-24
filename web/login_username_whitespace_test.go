package web

import (
	"net/url"
	"testing"
)

func TestLoginAcceptsTheUsernameExactlyAsSignupDid(t *testing.T) {
	fixture := newAuthHTTPFixture(t)
	typed := "bob " // trailing space, as autocomplete and paste leave it
	token := fixture.csrfToken(t, "/accounts/signup/")
	response := fixture.postForm(t, "/accounts/signup/", url.Values{
		"username": {typed}, "email": {"bob@example.com"},
		"password1": {"long-enough-1"}, "password2": {"long-enough-1"}, "csrf_token": {token},
	})
	response.Body.Close()
	if response.StatusCode != 303 {
		t.Fatalf("signup = %d", response.StatusCode)
	}
	token = fixture.csrfToken(t, "/")
	fixture.postForm(t, "/accounts/logout/", url.Values{"csrf_token": {token}}).Body.Close()
	token = fixture.csrfToken(t, "/accounts/login/")
	response = fixture.postForm(t, "/accounts/login/", url.Values{
		"username": {typed}, "password": {"long-enough-1"}, "csrf_token": {token},
	})
	response.Body.Close()
	if response.StatusCode != 303 {
		t.Errorf("login with the username typed at signup (%q) = %d, want 303", typed, response.StatusCode)
	}
}
