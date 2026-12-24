package docs_test

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// docRead returns the content of a file, named relative to docs/.
func docRead(t *testing.T, name string) string {
	t.Helper()
	content, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// The module is under the MIT licence, and the README says so.
func TestLicenceIsMIT(t *testing.T) {
	licence := strings.Join(strings.Fields(docRead(t, "../LICENSE")), " ")
	for _, fragment := range []string{
		"MIT License",
		"Copyright (c) 2026 bon5.co",
		"Permission is hereby granted, free of charge,",
		"The above copyright notice and this permission notice shall be included",
		`THE SOFTWARE IS PROVIDED "AS IS"`,
	} {
		if !strings.Contains(licence, fragment) {
			t.Errorf("LICENSE lacks %q", fragment)
		}
	}
	readme := docRead(t, "../README.md")
	for _, fragment := range []string{
		"\n## Licence\n",
		"<!-- RULING(Handler 2026-12-23): MIT, Copyright (c) 2026 bon5.co -->", // RULING(Handler 2026-12-23): MIT, Copyright (c) 2026 bon5.co
		"[MIT licence](LICENSE)",
	} {
		if !strings.Contains(readme, fragment) {
			t.Errorf("README.md lacks %q", fragment)
		}
	}
}

// docMinor returns the second number of a version such as v0.41.0.
func docMinor(version string) int {
	parts := strings.Split(version, ".")
	if len(parts) < 3 || parts[0] != "v0" {
		return -1
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return -1
	}
	return minor
}

// Both modules, CI and the README ask for the same Go release, and neither
// module selects a golang.org/x/text before v0.41.0.
func TestBothModulesPinTheSameVersions(t *testing.T) {
	for _, name := range []string{"../go.mod", "../e2e/go.mod"} {
		content := docRead(t, name)
		if !strings.Contains(content, "\ngo 1.26.12\n") {
			t.Errorf("%s does not ask for Go 1.26.12", name)
		}
		found := false
		for _, line := range strings.Split(content, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && fields[0] == "golang.org/x/text" {
				found = true
				if docMinor(fields[1]) < 41 {
					t.Errorf("%s requires golang.org/x/text %s", name, fields[1])
				}
			}
		}
		if !found {
			t.Errorf("%s does not require golang.org/x/text", name)
		}
	}
	for name, fragment := range map[string]string{
		"../.github/workflows/ci.yml": "GO_VERSION: 1.26.12\n",
		"../README.md":                "Requires Go 1.26.12 or newer.",
	} {
		if !strings.Contains(docRead(t, name), fragment) {
			t.Errorf("%s lacks %q", name, fragment)
		}
	}
}
