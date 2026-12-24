package management_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/bon5co/godjango/management"
)

// startproject explains itself like every other command, wherever the flag
// stands, and creates nothing.
func TestStartProjectHelp(t *testing.T) {
	for _, args := range [][]string{
		{"startproject", "--help"},
		{"startproject", "-h"},
		{"startproject", "--db", "sqlite", "bookshelf", "--help"},
	} {
		directory := t.TempDir()
		var out, problems bytes.Buffer
		status := management.ExecuteGlobal(context.Background(), args,
			management.GlobalOptions{Version: "v1.0.0", WorkingDirectory: directory},
			management.Streams{Out: &out, Err: &problems})
		if status != management.ExitOK || problems.Len() != 0 {
			t.Errorf("%v = %d, %q", args, status, problems.String())
		}
		for _, want := range []string{"usage: godjango startproject", "--db postgres|sqlite", "--orgs"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v does not name %q:\n%s", args, want, out.String())
			}
		}
		if entries, err := os.ReadDir(directory); err != nil || len(entries) != 0 {
			t.Errorf("%v left %v, %v", args, entries, err)
		}
	}
}
