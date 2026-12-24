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
	"time"

	gdproject "github.com/bon5co/godjango/project"
)

type lateCheckedApp struct{ commandApp }

func (lateCheckedApp) Checks() []gdproject.Check {
	return []gdproject.Check{{Name: "library.connected", Run: func(ctx context.Context) error { return ctx.Err() }}}
}

// lateOptions is a project whose services fail with failure, or with the error
// of the context when failure is nil.
func lateOptions(t *testing.T, failure error) ProjectOptions {
	t.Helper()
	configured, err := gdproject.New(commandSettings{}, lateCheckedApp{commandApp("library")})
	if err != nil {
		t.Fatal(err)
	}
	fail := func(ctx context.Context) error {
		if failure != nil {
			return failure
		}
		return ctx.Err()
	}
	chosen := &ExitError{Code: 7, Err: errors.New("supplier closed")}
	returning := func(name string, result error) Command {
		return Command{Name: name, Run: func(context.Context, []string, Streams) error { return result }}
	}
	return ProjectOptions{
		Project:          configured,
		WorkingDirectory: newFixtureProject(t, "example.com/bookshelf", map[string]string{}),
		Services: ProjectServices{
			Migrations: func(ctx context.Context) (MigrationManager, func() error, error) {
				return nil, nil, fail(ctx)
			},
			Users: func(ctx context.Context) (UserManager, func() error, error) {
				return nil, nil, fail(ctx)
			},
			RunServer:     func(ctx context.Context, _ []string, _ Streams) error { return fail(ctx) },
			DatabaseShell: func(ctx context.Context, _ []string, _ Streams) error { return fail(ctx) },
		},
		Commands: []Command{
			returning("fail", errors.New("supplier unreachable")),
			returning("chosen", chosen),
			returning("chosen-cancel", &ExitError{Code: 7, Err: context.Canceled}),
		},
	}
}

var lateBuiltInCommands = []string{
	"migrate",
	"migrationstatus",
	"createsuperuser --noinput --username root --email root@example.com",
	"changepassword alice",
	"runserver",
	"dbshell",
}

func lateRun(ctx context.Context, options ProjectOptions, line string) (int, string) {
	var output, errorOutput bytes.Buffer
	status := ExecuteProject(ctx, strings.Fields(line), options,
		Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
	return status, errorOutput.String()
}

// A built-in command whose context the caller had cancelled was cancelled, and
// says nothing about another status. Every other exit status stays what it is.
func TestCancelledCommandExitStatuses(t *testing.T) {
	t.Run("built-in commands", lateCancelledBuiltInCommands)
	t.Run("other statuses", lateOtherStatuses)
}

func lateCancelledBuiltInCommands(t *testing.T) {
	t.Setenv("GODJANGO_SUPERUSER_PASSWORD", "long-enough-1")
	t.Setenv("GODJANGO_PASSWORD", "long-enough-1")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, test := range []struct {
		name    string
		failure error
		printed string
	}{
		{name: "the error of the context"},
		{name: "wrapped", failure: fmt.Errorf("open database: %w", context.Canceled)},
		// Not every driver wraps the error of the context.
		{name: "worded by a driver", failure: errors.New("interrupted (9)"), printed: "interrupted (9)"},
	} {
		options := lateOptions(t, test.failure)
		commands := lateBuiltInCommands
		if test.failure == nil {
			commands = append([]string{"check"}, commands...)
		}
		for _, line := range commands {
			status, printed := lateRun(cancelled, options, line)
			if status != ExitCanceled {
				t.Errorf("%s: %s: status %d, want 130; errors %q", test.name, line, status, printed)
			}
			if strings.Contains(printed, "status") || !strings.Contains(printed, test.printed) ||
				test.printed == "" && printed != "" {
				t.Errorf("%s: %s: errors %q, want %q", test.name, line, printed, test.printed)
			}
		}
	}
	// A built-in command that ends with the error of a cancelled context is
	// cancelled, whichever context it was.
	options := lateOptions(t, fmt.Errorf("open database: %w", context.Canceled))
	for _, line := range lateBuiltInCommands {
		if status, printed := lateRun(context.Background(), options, line); status != ExitCanceled {
			t.Errorf("%s: status %d, want 130; errors %q", line, status, printed)
		}
	}
}

func lateOtherStatuses(t *testing.T) {
	t.Setenv("GODJANGO_PASSWORD", "long-enough-1")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Hour))
	defer stop()
	plain := lateOptions(t, nil)
	chosen := lateOptions(t, &ExitError{Code: 3, Err: errors.New("shell failed")})
	for _, test := range []struct {
		name    string
		ctx     context.Context
		options ProjectOptions
		line    string
		status  int
	}{
		{"a command a service gave a status", cancelled, chosen, "dbshell", 3},
		{"a command a service gave a status", cancelled, chosen, "migrate", 3},
		{"a status the command chose", cancelled, plain, "chosen", 7},
		{"a status the command chose for a cancel", cancelled, plain, "chosen-cancel", 7},
		{"a command of the project that failed", cancelled, plain, "fail", ExitFailure},
		{"an unknown command", cancelled, plain, "publish", ExitUsage},
		{"an unknown flag", cancelled, plain, "migrate --fake", ExitUsage},
		{"a missing argument", cancelled, plain, "changepassword", ExitUsage},
		{"an invalid name", cancelled, plain, "startapp Bad-Name", ExitUsage},
		{"a context that ran out of time", expired, plain, "migrate", ExitFailure},
		{"a failure without a cancel", context.Background(), lateOptions(t, errors.New("unreachable")), "migrate", ExitFailure},
	} {
		if status, printed := lateRun(test.ctx, test.options, test.line); status != test.status {
			t.Errorf("%s: %s: status %d, want %d; errors %q", test.name, test.line, status, test.status, printed)
		}
	}
}

func TestCancelledStartProjectExitsWith130(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	parent := t.TempDir()
	for _, test := range []struct {
		name   string
		status int
	}{
		{"bookshelf", ExitCanceled},
		{"Bad-Name", ExitUsage},
		{"func", ExitUsage},
	} {
		var output, errorOutput bytes.Buffer
		status := ExecuteGlobal(cancelled, []string{"startproject", test.name},
			GlobalOptions{Version: "v1.0.0", WorkingDirectory: parent},
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
		if status != test.status {
			t.Errorf("startproject %s: status %d, want %d; errors %q", test.name, status, test.status, errorOutput.String())
		}
		if _, err := os.Stat(filepath.Join(parent, test.name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("startproject %s left its directory: %v", test.name, err)
		}
	}
}
