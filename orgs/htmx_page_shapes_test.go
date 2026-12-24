package orgs_test

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/bon5co/godjango/orgs/orgstest"
)

func keepPostgres() bool { return os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" }

// keepPost posts a form as client with headers of its own.
func keepPost(t *testing.T, env *orgstest.Env, client *orgstest.Client, path string, values url.Values, header http.Header) *orgstest.Page {
	t.Helper()
	posted := url.Values{"csrf_token": {client.CSRFToken()}}
	for name, value := range values {
		posted[name] = value
	}
	request, err := http.NewRequest(http.MethodPost, env.Server.URL+path, strings.NewReader(posted.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	request.Header = header.Clone()
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, name := range []string{"godjango_session", "godjango_csrf"} {
		request.AddCookie(&http.Cookie{Name: name, Value: client.Cookie(name)})
	}
	response, err := http.DefaultTransport.RoundTrip(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return &orgstest.Page{T: t, Path: path, Status: response.StatusCode, Header: response.Header, Body: string(body)}
}

// keepEachEnvironment runs a test on a fresh environment of each database.
func keepEachEnvironment(t *testing.T, run func(t *testing.T, env *orgstest.Env)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) { run(t, orgstest.New(t)) })
	if keepPostgres() {
		t.Run("postgres", func(t *testing.T) { run(t, orgstest.New(t, orgstest.Postgres())) })
	}
}

func TestPagesAskedForOverHTMXComeWholeAndRefusedFormsComeAlone(t *testing.T) {
	keepEachEnvironment(t, func(t *testing.T, env *orgstest.Env) {
		olga := env.NewUser("olga")
		env.CreateOrganization(olga, "Acme", "acme")
		browser := env.LoginAs(olga)

		newPage := browser.GetHTMX("/orgs/new/")
		if newPage.H1() != "New organization" || !newPage.Contains("The slug is the address") {
			t.Errorf("GET /orgs/new/ over htmx: %s", newPage.Body)
		}
		for name, test := range map[string]struct {
			path, action string
			values       url.Values
		}{
			"rename":       {"/o/acme/settings/", "/o/acme/settings/", url.Values{"name": {""}}},
			"delete":       {"/o/acme/delete/", "/o/acme/delete/", url.Values{"confirm": {"nope"}}},
			"organization": {"/orgs/new/", "/orgs/new/", url.Values{"name": {""}}},
		} {
			swapped := browser.PostFormHTMX(test.path, test.values)
			if swapped.Status != http.StatusUnprocessableEntity {
				t.Fatalf("%s: status = %d, want 422", name, swapped.Status)
			}
			forms := swapped.Forms()
			if swapped.H1() != "" || len(forms) != 1 || forms[0].Action != test.action {
				t.Errorf("%s over htmx is not the posted form alone: %s", name, swapped.Body)
			}
			// A boosted form replaces the body, so it gets the whole page.
			boosted := keepPost(t, env, browser, test.path, test.values, http.Header{
				"HX-Request": {"true"}, "HX-Boosted": {"true"},
			})
			if boosted.Status != http.StatusUnprocessableEntity || boosted.H1() == "" || !boosted.Contains("<!doctype html>") {
				t.Errorf("%s boosted = %d: %s", name, boosted.Status, boosted.Body)
			}
		}
		refused := browser.PostForm("/o/acme/settings/", url.Values{"name": {""}})
		if refused.H1() != "Settings" || !refused.Contains("Slug: acme") {
			t.Errorf("a refused form without htmx: %s", refused.Body)
		}
	})
}
