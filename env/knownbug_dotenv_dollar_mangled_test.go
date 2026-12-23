package env_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bon5co/godjango/env"
	"github.com/bon5co/godjango/internal/knownbug"
)

// Source: docs/environment.md documents precedence and parse errors and no
// interpolation; invariant: the configured value is the loaded value, or
// startup fails. Django secret keys are drawn from an alphabet containing '$'.
func TestIssue62DotEnvKeepsUnquotedDollarLiteral(t *testing.T) {
	knownbug.Expect(t, 62, "loaded \"t8rWq4nB6\" without error")
	for _, value := range []string{"k9$mQ2vX7pL", "$Zt8rWq4nB6"} {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, ".env"), []byte("SESSION_SECRET="+value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var secret env.Secret
		err := env.New(env.Required("SESSION_SECRET", &secret)).Load(
			env.WithEnvironment(nil),
			env.WithWorkingDirectory(directory),
		)
		if err == nil && secret.Reveal() != value {
			t.Errorf("wrote %q, loaded %q without error", value, secret.Reveal())
		}
	}
}
