package env_test

import (
	"testing"

	"github.com/bon5co/godjango/env"
)

// Source: docs/environment.md "Required values have no fallback"; Django
// refuses to start with an empty SECRET_KEY ("The SECRET_KEY setting must not
// be empty"). The generated project signs with derive("") when SESSION_SECRET
// is defined but blank, a value anyone can compute.
func TestRequiredSecretThatIsEmptyFailsStartup(t *testing.T) {
	var secret env.Secret
	err := env.New(env.Required("SESSION_SECRET", &secret)).Load(
		env.WithEnvironment(map[string]string{"SESSION_SECRET": ""}),
		env.WithoutDotEnv(),
	)
	if err == nil {
		t.Errorf("Load() accepted an empty required secret")
	}
}
