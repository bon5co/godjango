package orgs_test

import (
	"io"
	"net/http"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func TestHeadAnswersOnTheOrganizationPages(t *testing.T) {
	env := orgstest.New(t)
	alice := env.NewUser("alice")
	env.CreateOrganization(alice, "Acme", "acme")
	jar := env.LoginAs(alice)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{"/", "/o/acme/", "/o/acme", "/o/acme/members/", "/o/acme/settings/", "/o/other/", "/orgs/"} {
		want := jar.Get(path).Status
		request, err := http.NewRequest(http.MethodHead, env.Server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		request.AddCookie(&http.Cookie{Name: "godjango_session", Value: jar.Cookie("godjango_session")})
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != want || len(body) != 0 {
			t.Errorf("HEAD %s = %d with %d bytes, GET = %d", path, response.StatusCode, len(body), want)
		}
	}
}
