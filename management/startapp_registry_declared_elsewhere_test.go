package management

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// A registry file that is missing is written unless the package declares its
// function already: a second one would stop the project building.
func TestStartAppWritesAMissingRegistryOnlyOnce(t *testing.T) {
	t.Run("declared elsewhere", lateRegistryDeclaredElsewhere)
	t.Run("declared nowhere", lateRegistryDeclaredNowhere)
}

func lateRegistryDeclaredElsewhere(t *testing.T) {
	appsElsewhere := "package project\n\nfunc Apps() []any { return nil }\n"
	commandsElsewhere := "package project\n\nfunc Commands() []any { return nil }\n"
	for _, test := range []struct {
		name                  string
		apps, commands        string
		file, content         string
		missing, line, within string
	}{
		{"Apps in another file", "", genEmptyCommands, "wiring.go", appsElsewhere,
			"apps.go", "library.New()", "Apps()"},
		{"Commands in another file", genEmptyApps, "", "wiring.go", commandsElsewhere,
			"commands.go", "library.Commands(Services())...", "Commands()"},
		{"Apps is a variable", "", genEmptyCommands, "wiring.go",
			"package project\n\nvar Apps = func() []any { return nil }\n", "apps.go", "library.New()", "Apps"},
		{"Apps in a test of the package", "", genEmptyCommands, "wiring_test.go", appsElsewhere,
			"apps.go", "library.New()", "Apps"},
		{"Apps under a build tag of this system", "", genEmptyCommands, "wiring.go",
			"//go:build !plan9\n\n" + appsElsewhere, "apps.go", "library.New()", "Apps"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := genSkeleton(t, test.apps, test.commands)
			genWrite(t, root, "internal/project/"+test.file, test.content)
			before := genSnapshot(t, root)
			err := (Scaffolder{}).StartApp(root, "library")
			if err == nil {
				t.Fatal("startapp succeeded")
			}
			var exit *ExitError
			if errors.As(err, &exit) && exit.Code != ExitFailure {
				t.Errorf("exit status %d, want %d", exit.Code, ExitFailure)
			}
			for _, fragment := range []string{
				"internal/project/" + test.file, "internal/project/" + test.missing,
				test.line, test.within, `"bookshelf/apps/library"`,
			} {
				if !strings.Contains(err.Error(), fragment) {
					t.Errorf("the message does not name %q: %v", fragment, err)
				}
			}
			if after := genSnapshot(t, root); !reflect.DeepEqual(before, after) {
				t.Errorf("startapp changed the project: %v", after)
			}
		})
	}
}

// What the package does not declare for this build does not stand in the way of
// writing the registry.
func lateRegistryDeclaredNowhere(t *testing.T) {
	for _, test := range []struct{ name, file, content string }{
		{"a method", "wiring.go", "package project\n\ntype wiring struct{}\n\nfunc (wiring) Apps() {}\nfunc (wiring) Commands() {}\n"},
		{"a file left out of builds", "generate.go", "//go:build ignore\n\npackage main\n\nfunc Apps() {}\nfunc Commands() {}\n"},
		{"a test package of its own", "wiring_test.go", "package project_test\n\nfunc Apps() {}\nfunc Commands() {}\n"},
		{"a name within a function", "wiring.go", "package project\n\nfunc wiring() {\n\tApps := 1\n\t_ = Apps\n}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := genSkeleton(t, "", "")
			genWrite(t, root, "internal/project/"+test.file, test.content)
			if err := (Scaffolder{}).StartApp(root, "library"); err != nil {
				t.Fatal(err)
			}
			for file, entry := range map[string]string{
				"internal/project/apps.go":     "library.New(),",
				"internal/project/commands.go": "library.Commands(services)",
			} {
				if content := readGenerated(t, root, file); !strings.Contains(content, entry) {
					t.Errorf("%s does not hold %q:\n%s", file, entry, content)
				}
			}
		})
	}
}
