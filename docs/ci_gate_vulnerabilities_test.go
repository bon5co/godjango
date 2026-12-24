package docs_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// docRunVulnerabilityGate runs "scripts/ci.sh vulnerabilities" with a go that
// records where and how it was called and fails in the directory failIn.
func docRunVulnerabilityGate(t *testing.T, failIn string) (string, error) {
	t.Helper()
	stubs := t.TempDir()
	log := filepath.Join(stubs, "calls")
	stub := "#!/bin/sh\necho \"$(basename \"$PWD\") $*\" >>\"" + log + "\"\n" +
		"[ \"$(basename \"$PWD\")\" != \"" + failIn + "\" ]\n"
	if err := os.WriteFile(filepath.Join(stubs, "go"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", "scripts/ci.sh", "vulnerabilities")
	command.Dir = ".."
	command.Env = append(os.Environ(), "PATH="+stubs+":/usr/bin:/bin")
	out, runError := command.CombinedOutput()
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the gate ran no go command: %v\n%s", runError, out)
	}
	return string(calls), runError
}

// docs/ci.md: a pinned govulncheck scans both modules, and a finding in either
// one fails the gate.
func TestVulnerabilityGateScansBothModules(t *testing.T) {
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	framework := filepath.Base(root)

	calls, err := docRunVulnerabilityGate(t, "no module")
	if err != nil {
		t.Fatalf("the gate fails when both scans pass: %v\n%s", err, calls)
	}
	want := framework + " run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...\n" +
		"e2e run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -test -tags=e2e ./...\n"
	if calls != want {
		t.Errorf("the gate ran\n%s\nwant\n%s", calls, want)
	}
	for _, module := range []string{framework, "e2e"} {
		if calls, err := docRunVulnerabilityGate(t, module); err == nil {
			t.Errorf("a failed scan of %s passes the gate:\n%s", module, calls)
		}
	}
}

// docs/ci.md: CI runs the scan in the Static job, which is a required check.
func TestStaticJobRunsTheVulnerabilityGate(t *testing.T) {
	workflow := docRead(t, "../.github/workflows/ci.yml")
	_, static, found := strings.Cut(workflow, "\n  static:\n")
	static, _, more := strings.Cut(static, "\n  race:\n")
	if !found || !more {
		t.Fatal("the workflow has no static job followed by a race job")
	}
	if !strings.Contains(static, "scripts/ci.sh vulnerabilities") {
		t.Error("the Static job does not run scripts/ci.sh vulnerabilities")
	}
	if !strings.Contains(docRead(t, "ci.md"), "scripts/ci.sh vulnerabilities") {
		t.Error("docs/ci.md does not list the vulnerability gate")
	}
}
