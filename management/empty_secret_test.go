package management

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// emptySecretOutput stops the server as soon as it reports that it is listening.
type emptySecretOutput struct {
	mu     sync.Mutex
	text   bytes.Buffer
	cancel context.CancelFunc
}

func (output *emptySecretOutput) Write(p []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	output.text.Write(p)
	if strings.Contains(output.text.String(), "Listening on") {
		output.cancel()
	}
	return len(p), nil
}

// Django, which this setting mirrors, refuses to start: "The SECRET_KEY setting
// must not be empty." An empty value is what a deployment gets from an
// unresolved variable or a "SESSION_SECRET=" line copied from a template.
func TestServerRefusesAnEmptySessionSecret(t *testing.T) {
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	scaffolder := Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: frameworkRoot, Database: "sqlite"}
	root, err := scaffolder.StartProject(context.Background(), t.TempDir(), "bookshelf")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SESSION_SECRET", "")
	t.Setenv("DATABASE_URL", "sqlite:./db.sqlite")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	output := &emptySecretOutput{cancel: cancel}
	code := ExecuteGlobal(ctx, []string{"runserver", "127.0.0.1:0"},
		GlobalOptions{WorkingDirectory: root}, Streams{Out: output, Err: output})
	output.mu.Lock()
	defer output.mu.Unlock()
	if strings.Contains(output.text.String(), "Listening on") {
		t.Fatalf("server started with an empty SESSION_SECRET:\n%s", output.text.String())
	}
	if code != ExitFailure {
		t.Fatalf("exit = %d, want %d; output = %q", code, ExitFailure, output.text.String())
	}
}
