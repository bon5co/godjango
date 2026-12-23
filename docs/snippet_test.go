package docs_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// goSnippet returns the first Go block of the document that contains marker.
func goSnippet(t *testing.T, document, marker string) string {
	t.Helper()
	content, err := os.ReadFile(document)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range strings.Split(string(content), "\n```go\n")[1:] {
		body, _, _ := strings.Cut(part, "\n```")
		if strings.Contains(body, marker) {
			return body
		}
	}
	t.Skipf("no Go block with %q in %s any more", marker, document)
	return ""
}

// runGo runs a go command in a scratch module named "snippet" that uses this
// checkout and holds the given files.
func runGo(t *testing.T, files map[string]string, args ...string) (string, error) {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	framework, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile(filepath.Join(root, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	version := regexp.MustCompile(`(?m)^go \S+$`).Find(framework)
	files["go.mod"] = fmt.Sprintf("module snippet\n\n%s\n\nrequire github.com/bon5co/godjango v0.0.0\n\nreplace github.com/bon5co/godjango => %s\n", version, root)
	files["go.sum"] = string(sums)
	directory := t.TempDir()
	for name, content := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("go", args...)
	command.Dir = directory
	command.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off")
	output, err := command.CombinedOutput()
	return string(output), err
}
