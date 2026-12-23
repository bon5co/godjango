package orgs_test

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/bon5co/godjango/internal/knownbug"
	"github.com/bon5co/godjango/orgs/orgstest"
)

// An email address is at most 254 characters (RFC 5321; Django's EmailField
// max_length; the invitation form of the same framework enforces it). The
// signup form is anonymous and the address is rendered on every member list.
func TestIssue79SignupRefusesAnOverlongEmail(t *testing.T) {
	knownbug.Expect(t, 79, "character email = 303, want 422")
	dialects := map[string][]orgstest.Option{"sqlite": nil}
	if os.Getenv("GODJANGO_TEST_DATABASE_URL") != "" {
		dialects["postgres"] = []orgstest.Option{orgstest.Postgres()}
	}
	for name, options := range dialects {
		t.Run(name, func(t *testing.T) {
			env := orgstest.New(t, options...)
			page := env.Anonymous().PostForm("/accounts/signup/", url.Values{
				"username":  {"long"},
				"email":     {"a@" + strings.Repeat("b", 100_000) + ".com"},
				"password1": {"correct horse battery"},
				"password2": {"correct horse battery"},
			})
			if page.Status != http.StatusUnprocessableEntity {
				t.Fatalf("signup with a 100006-character email = %d, want 422", page.Status)
			}
		})
	}
}
