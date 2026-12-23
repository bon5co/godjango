package management

import (
	"net/url"
	"regexp"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
)

// README.md "Quickstart" ends with "Then open /accounts/login/". The person who
// follows it signs in and must land on a page, not on a 404.
func TestIssue58FirstLoginOfTheQuickstartLandsOnAPage(t *testing.T) {
	knownbug.Expect(t, 58, "and that page is 404")
	root := generateShape(t, projectShape{"sqlite", false})
	manage(t, root, "", nil, "migrate")
	manage(t, root, "correct horse battery\n", nil, "createsuperuser", "--username", "root", "--email", "root@example.com", "--password-stdin")
	server := startGeneratedServer(t, root, nil)
	_, page := server.get(t, "/accounts/login/")
	token := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(page)
	if token == nil {
		t.Fatalf("no login form: %s", page)
	}
	response, err := server.client.PostForm(server.base+"/accounts/login/", url.Values{
		"username": {"root"}, "password": {"correct horse battery"}, "csrf_token": {token[1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	target := response.Header.Get("Location")
	landed, body := server.get(t, target)
	if landed.StatusCode >= 400 {
		t.Errorf("login answered %d to %q, and that page is %d %q", response.StatusCode, target, landed.StatusCode, body)
	}
}
