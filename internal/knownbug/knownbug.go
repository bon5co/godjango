// Package knownbug marks tests of bugs that are known and not fixed yet.
//
// Such a test asserts the intended behaviour, so it fails. Expect pins that
// failure: the suite stays green while the bug is there, and goes red when the
// test fails for another reason or starts to pass, which is the moment to remove
// the marker and close the issue.
package knownbug

import (
	"bytes"
	"os"
	"os/exec"
	"testing"
	"time"
)

// childEnv holds the name of the one test a child process runs for real.
const childEnv = "GODJANGO_KNOWN_BUG_TEST"

// Expect is the first statement of a test function (not of a subtest). issue is
// the GitHub issue of the bug, and failure a part of the message the test fails
// with because of it. The test itself runs in a child process of the same test
// binary; here it ends as skipped, naming the issue.
func Expect(t *testing.T, issue int, failure string) {
	t.Helper()
	if os.Getenv(childEnv) == t.Name() {
		return
	}
	arguments := []string{"-test.run=^" + t.Name() + "$", "-test.v", "-test.count=1"}
	if deadline, ok := t.Deadline(); ok {
		arguments = append(arguments, "-test.timeout="+time.Until(deadline).String())
	}
	command := exec.CommandContext(t.Context(), os.Args[0], arguments...)
	command.Env = append(os.Environ(), childEnv+"="+t.Name())
	output, err := command.CombinedOutput()
	switch {
	case bytes.Contains(output, []byte("--- SKIP: "+t.Name()+" ")):
		t.Skipf("issue #%d cannot be tested here:\n%s", issue, output)
	case err == nil:
		t.Fatalf("issue #%d looks fixed: this test passes. Remove knownbug.Expect from it and close the issue.", issue)
	case !bytes.Contains(output, []byte(failure)):
		t.Fatalf("issue #%d: want the failure %q, got:\n%s", issue, failure, output)
	}
	t.Skipf("known bug, issue #%d", issue)
}
