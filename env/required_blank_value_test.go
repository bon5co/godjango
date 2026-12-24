package env_test

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bon5co/godjango/env"
)

func TestRequiredValueThatIsBlankIsAsGoodAsMissing(t *testing.T) {
	var (
		text     string
		secret   env.Secret
		number   int
		flag     bool
		duration time.Duration
		address  url.URL
		list     []string
	)
	for kind, declaration := range map[string]env.Declaration{
		"string":   env.Required("NAME", &text),
		"Secret":   env.Required("NAME", &secret),
		"int":      env.Required("NAME", &number),
		"bool":     env.Required("NAME", &flag),
		"duration": env.Required("NAME", &duration),
		"URL":      env.Required("NAME", &address),
		"list":     env.Required("NAME", &list),
	} {
		for _, blank := range []string{"", " ", "  \t\r\n", "\u00a0"} {
			err := env.New(declaration).Load(
				env.WithEnvironment(map[string]string{"NAME": blank}), env.WithoutDotEnv())
			if !errors.Is(err, env.ErrInvalidEnvironment) ||
				!strings.Contains(err.Error(), "NAME is required") ||
				!strings.Contains(err.Error(), "set but empty") {
				t.Errorf("%s %q: Load = %v", kind, blank, err)
			}
		}
	}
	err := env.New(env.Required("NAME", &text)).Load(env.WithEnvironment(nil), env.WithoutDotEnv())
	if err == nil || !strings.Contains(err.Error(), "NAME is required") || strings.Contains(err.Error(), "set but empty") {
		t.Errorf("missing: Load = %v", err)
	}
}

func TestRequiredValueFromDotEnvAndOptionalValues(t *testing.T) {
	directory := t.TempDir()
	content := "FROM_FILE=\nQUOTED=\"  \"\nOVERRIDDEN=value\nKEPT= x \n"
	if err := os.WriteFile(filepath.Join(directory, ".env"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var value string
	for _, name := range []string{"FROM_FILE", "QUOTED", "OVERRIDDEN"} {
		err := env.New(env.Required(name, &value)).Load(
			env.WithEnvironment(map[string]string{"OVERRIDDEN": ""}), env.WithWorkingDirectory(directory))
		if err == nil || !strings.Contains(err.Error(), name+" is required") {
			t.Errorf("%s: Load = %v", name, err)
		}
	}

	// A value with more than white space is given as it is, and an optional
	// variable that is empty is empty, not its default.
	var kept, spaced, optional string
	err := env.New(
		env.Required("KEPT", &kept),
		env.Required("SPACED", &spaced),
		env.Optional("OPTIONAL", &optional, "default"),
	).Load(env.WithEnvironment(map[string]string{"SPACED": " y ", "OPTIONAL": ""}), env.WithWorkingDirectory(directory))
	if err != nil || kept != "x" || spaced != " y " || optional != "" {
		t.Errorf("Load = %v; kept %q, spaced %q, optional %q", err, kept, spaced, optional)
	}
}
