package docs_test

import (
	"os"
	"strings"
	"testing"
)

// v1.0.0 documentation must not announce shipped features as future work:
// createsuperuser, changepassword, makemigration and the provider interfaces
// all exist.
func TestShippedFeaturesAreNotDescribedAsFuture(t *testing.T) {
	for document, phrase := range map[string]string{
		"auth-persistence.md": "Future `createsuperuser` and `changepassword` commands",
		"migrations.md":       "command will call the framework scaffolder",
		"projects.md":         "when those packages land",
	} {
		content, err := os.ReadFile(document)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.Join(strings.Fields(string(content)), " "), phrase) {
			t.Errorf("%s still says %q", document, phrase)
		}
	}
}
