package management

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gdproject "github.com/bon5co/godjango/project"
)

// 0 is success, 1 a command that failed, 2 wrong usage, 130 cancelled, and an
// *ExitError keeps its code, for built-in and custom commands alike.
func TestCLIExitStatuses(t *testing.T) {
	root := newFixtureProject(t, "example.com/bookshelf", map[string]string{
		"apps/library/migrations/.keep": "",
		"apps/reviews/migrations/.keep": "",
	})
	configured, err := gdproject.New(commandSettings{}, commandApp("library"), commandApp("reviews"))
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("supplier database is unreachable")
	returning := func(name string, result error) Command {
		return Command{Name: name, Run: func(context.Context, []string, Streams) error { return result }}
	}
	options := ProjectOptions{
		Project:          configured,
		WorkingDirectory: root,
		Services: ProjectServices{
			Migrations: func(context.Context) (MigrationManager, func() error, error) {
				return nil, nil, failure
			},
			Users: func(context.Context) (UserManager, func() error, error) {
				return &fakeUserManager{}, nil, nil
			},
			RunServer: func(ctx context.Context, args []string, streams Streams) error {
				return RunDevelopmentServer(ctx, 0, args, streams)
			},
			DatabaseShell: func(context.Context, []string, Streams) error {
				return &ExitError{Code: 3, Err: failure}
			},
		},
		Commands: []Command{
			returning("succeed", nil),
			returning("fail", failure),
			returning("cancel", fmt.Errorf("import stopped: %w", context.Canceled)),
			returning("seven", &ExitError{Code: 7, Err: failure}),
			returning("misused", &ExitError{Code: ExitUsage, Err: failure}),
		},
	}
	t.Setenv("GODJANGO_PASSWORD", "")
	for _, test := range []struct {
		args    string
		status  int
		printed string
	}{
		{args: "succeed", status: ExitOK},
		{args: "--help", status: ExitOK},
		{args: "migrate --help", status: ExitOK},

		{args: "fail", status: ExitFailure, printed: "unreachable"},
		{args: "migrate", status: ExitFailure, printed: "unreachable"},
		{args: "migrationstatus", status: ExitFailure, printed: "unreachable"},

		{args: "publish", status: ExitUsage, printed: "unknown command"},
		{args: "--quiet", status: ExitUsage, printed: "unknown flag"},
		{args: "migrate --fake", status: ExitUsage, printed: "unknown flag"},
		{args: "check everything", status: ExitUsage, printed: "everything"},
		{args: "changepassword", status: ExitUsage, printed: "arg"},
		{args: "changepassword alice bob", status: ExitUsage, printed: "arg"},
		{args: "startapp", status: ExitUsage, printed: "arg"},
		{args: "makemigration one two", status: ExitUsage, printed: "arg"},
		{args: "runserver 127.0.0.1:8000 127.0.0.1:8001", status: ExitUsage, printed: "at most one address"},
		{args: "startapp Bad-Name", status: ExitUsage, printed: "Bad-Name"},
		{args: "makemigration Bad.Name --app library", status: ExitUsage, printed: "Bad.Name"},
		{args: "makemigration books --app music", status: ExitUsage, printed: "music"},
		{args: "makemigration books", status: ExitUsage, printed: "--app"},
		{args: "createsuperuser --noinput", status: ExitUsage, printed: "--username"},
		{args: "createsuperuser --noinput --username root", status: ExitUsage, printed: "--password-stdin"},
		{args: "createsuperuser --username root --email root@example.com", status: ExitUsage, printed: "terminal"},
		{args: "changepassword alice", status: ExitUsage, printed: "must not be empty"},

		{args: "cancel", status: ExitCanceled, printed: "import stopped"},

		{args: "seven", status: 7, printed: "unreachable"},
		{args: "misused", status: ExitUsage, printed: "unreachable"},
		{args: "dbshell", status: 3, printed: "unreachable"},
	} {
		t.Run(test.args, func(t *testing.T) {
			var output, errorOutput bytes.Buffer
			status := ExecuteProject(context.Background(), strings.Fields(test.args), options,
				Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
			if status != test.status {
				t.Fatalf("status = %d, want %d; errors %q", status, test.status, errorOutput.String())
			}
			if !strings.Contains(errorOutput.String(), test.printed) {
				t.Fatalf("errors = %q, want %q", errorOutput.String(), test.printed)
			}
		})
	}
	// Nothing was written by a command that was refused.
	for _, name := range []string{"apps/Bad-Name", "apps/library/migrations/Bad.Name"} {
		if matches, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(name)) + "*"); len(matches) != 0 {
			t.Errorf("a refused command wrote %v", matches)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "apps", "library", "migrations", ".keep")); err != nil {
		t.Fatal(err)
	}
}

// The installed command answers 2 for wrong usage and outside a project.
func TestCLIGlobalUsageStatuses(t *testing.T) {
	outside := t.TempDir()
	for _, test := range []struct {
		args    []string
		status  int
		printed string
	}{
		{args: []string{"startproject"}, status: ExitUsage, printed: "usage"},
		{args: []string{"startproject", "one", "two"}, status: ExitUsage, printed: "usage"},
		{args: []string{"startproject", "--db", "oracle", "shelf"}, status: ExitUsage, printed: "usage"},
		{args: []string{"startproject", "Bad-Name"}, status: ExitUsage, printed: "Bad-Name"},
		{args: []string{"migrate"}, status: ExitUsage, printed: "project not found"},
	} {
		var output, errorOutput bytes.Buffer
		status := ExecuteGlobal(context.Background(), test.args,
			GlobalOptions{Version: "v1.0.0", WorkingDirectory: outside},
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
		if status != test.status || !strings.Contains(errorOutput.String(), test.printed) {
			t.Errorf("%v: status %d, errors %q; want %d and %q",
				test.args, status, errorOutput.String(), test.status, test.printed)
		}
	}
	// A project that cannot be made for another reason is a failure.
	if err := os.Mkdir(filepath.Join(outside, "shelf"), 0o755); err != nil {
		t.Fatal(err)
	}
	var errorOutput bytes.Buffer
	status := ExecuteGlobal(context.Background(), []string{"startproject", "shelf"},
		GlobalOptions{Version: "v1.0.0", WorkingDirectory: outside},
		Streams{In: &bytes.Buffer{}, Out: &bytes.Buffer{}, Err: &errorOutput})
	if status != ExitFailure {
		t.Fatalf("status = %d, want %d; errors %q", status, ExitFailure, errorOutput.String())
	}
}
