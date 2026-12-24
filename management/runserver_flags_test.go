package management

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

var (
	lateServerFlags = []string{"--nope", "-x", "--", "--port=9000", "127.0.0.1:8000 --nope", "--nope --help"}
	lateServerHelp  = []string{"--help", "-h", "127.0.0.1:8000 --help", "--help --nope"}
)

// runserver takes an address and no flags: what starts with "-" is wrong usage
// and nothing is started. --help and -h print the usage.
func TestRunserverCommandRefusesFlags(t *testing.T) {
	var started [][]string
	options := ProjectOptions{
		WorkingDirectory: t.TempDir(),
		Services: ProjectServices{
			RunServer: func(_ context.Context, args []string, _ Streams) error {
				started = append(started, args)
				return nil
			},
			DatabaseShell: func(_ context.Context, args []string, _ Streams) error {
				started = append(started, args)
				return nil
			},
		},
	}
	run := func(line string) (int, string, string) {
		started = nil
		var output, errorOutput bytes.Buffer
		status := ExecuteProject(context.Background(), strings.Fields(line), options,
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
		return status, output.String(), errorOutput.String()
	}
	for _, line := range lateServerFlags {
		status, _, printed := run("runserver " + line)
		if status != ExitUsage || !strings.Contains(printed, "unknown flag") || len(started) != 0 {
			t.Errorf("runserver %s: status %d, errors %q, started with %q", line, status, printed, started)
		}
	}
	for _, line := range lateServerHelp {
		status, output, printed := run("runserver " + line)
		if status != ExitOK || !strings.Contains(output, "runserver [address]") || printed != "" || len(started) != 0 {
			t.Errorf("runserver %s: status %d, output %q, errors %q, started with %q", line, status, output, printed, started)
		}
	}
	// An address is handed over, and dbshell leaves every argument to the shell
	// of the database, "--help" included.
	for _, line := range []string{
		"runserver", "runserver 127.0.0.1:9000", "runserver :9000",
		"dbshell --help", "dbshell -h db.example.com",
	} {
		status, _, printed := run(line)
		if status != ExitOK || len(started) != 1 || !slices.Equal(started[0], strings.Fields(line)[1:]) {
			t.Errorf("%s: status %d, errors %q, started with %q", line, status, printed, started)
		}
	}
}

// Neither the installed command nor RunDevelopmentServer compiles anything for
// arguments that start no server: without a go tool that would fail otherwise.
func TestRunserverFlagsCompileNothing(t *testing.T) {
	root := newFixtureProject(t, "example.com/bookshelf", map[string]string{
		"cmd/manage/main.go": "package main\n\nfunc main() {}\n",
		"cmd/server/main.go": "package main\n\nfunc main() {}\n",
	})
	t.Chdir(root)
	t.Setenv("PATH", t.TempDir())
	global := func(directory, line string) (int, string, string) {
		var output, errorOutput bytes.Buffer
		status := ExecuteGlobal(context.Background(), strings.Fields(line), GlobalOptions{WorkingDirectory: directory},
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &errorOutput})
		return status, output.String(), errorOutput.String()
	}
	direct := func(line string) (error, string) {
		var output bytes.Buffer
		err := RunDevelopmentServer(context.Background(), 0, strings.Fields(line),
			Streams{In: &bytes.Buffer{}, Out: &output, Err: &output})
		return err, output.String()
	}
	for _, directory := range []string{root, t.TempDir()} {
		for _, line := range lateServerFlags {
			status, output, printed := global(directory, "runserver "+line)
			if status != ExitUsage || !strings.Contains(printed, "unknown flag") || output != "" {
				t.Errorf("godjango runserver %s: status %d, output %q, errors %q", line, status, output, printed)
			}
		}
		for _, line := range lateServerHelp {
			status, output, printed := global(directory, "runserver "+line)
			if status != ExitOK || !strings.Contains(output, "runserver [address]") || printed != "" {
				t.Errorf("godjango runserver %s: status %d, output %q, errors %q", line, status, output, printed)
			}
		}
	}
	for _, line := range lateServerFlags {
		err, output := direct(line)
		var exitErr *ExitError
		if !errors.As(err, &exitErr) || exitErr.Code != ExitUsage || !strings.Contains(err.Error(), "unknown flag") {
			t.Errorf("RunDevelopmentServer(%q) = %v, output %q", line, err, output)
		}
	}
	for _, line := range lateServerHelp {
		if err, output := direct(line); err != nil || !strings.Contains(output, "runserver [address]") {
			t.Errorf("RunDevelopmentServer(%q) = %v, output %q", line, err, output)
		}
	}
}
