//go:build unix

package management

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bon5co/godjango/internal/knownbug"
)

type issue84Output struct{ ready chan struct{} }

func (output issue84Output) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "ready") {
		close(output.ready)
	}
	return len(p), nil
}

// The server shuts down cleanly on Ctrl-C, as Django's runserver does when
// quit with CONTROL-C. What the user then reads must not be a formatting of a
// nil error.
func TestIssue84InterruptedRunserverPrintsNoNilError(t *testing.T) {
	knownbug.Expect(t, 84, "interrupted with status 130: <nil>")
	root := t.TempDir()
	for name, content := range map[string]string{
		ProjectMarker: "module=shelf\n",
		"go.mod":      "module shelf\n\ngo 1.26.5\n",
		"cmd/server/main.go": `package main

import (
	"fmt"
	"os"
	"os/signal"
)

func main() {
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	fmt.Println("ready")
	<-interrupt
}
`,
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	ready := make(chan struct{})
	go func() {
		select {
		case <-ready:
			_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		case <-ctx.Done():
		}
	}()
	var stderr bytes.Buffer
	code := ExecuteProject(ctx, []string{"runserver"}, ProjectOptions{
		WorkingDirectory: root,
		Services: ProjectServices{
			RunServer: func(ctx context.Context, args []string, streams Streams) error {
				return RunProjectProgram(ctx, root, "./cmd/server", args, streams)
			},
		},
	}, Streams{In: &bytes.Buffer{}, Out: issue84Output{ready}, Err: &stderr})
	if strings.Contains(stderr.String(), "<nil>") {
		t.Fatalf("exit %d; Ctrl-C printed %q", code, stderr.String())
	}
}
