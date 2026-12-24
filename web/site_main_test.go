//go:build unix

package web

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/bon5co/godjango/auth"
	"github.com/bon5co/godjango/database"
	"github.com/bon5co/godjango/project"
)

// TestSiteMainProcess is the server program of the tests below: a process of
// its own, because Main reads the arguments and the signals of the process.
func TestSiteMainProcess(t *testing.T) {
	scenario := os.Getenv("SITE_MAIN_SCENARIO")
	if scenario == "" {
		t.Skip("run by the tests of Main")
	}
	os.Args = []string{os.Args[0], "127.0.0.1:0"}
	os.Exit(Main(func() (Site, error) {
		if scenario == "settings" {
			return Site{}, errors.New("SESSION_SECRET is required")
		}
		site := siteOf(t, database.DefaultSQLiteConfig("sqlite:"+os.Getenv("SITE_MAIN_DATABASE")))
		if scenario == "arguments" {
			os.Args = append(os.Args, "second")
		}
		if scenario == "signal while starting" {
			configured, err := project.New(siteSettings{}, auth.App, siteApp{
				check: func(ctx context.Context) error {
					if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				},
			})
			if err != nil {
				return Site{}, err
			}
			site.Project = configured
		}
		return site, nil
	}))
}

func siteMainCommand(t *testing.T, scenario string) (*exec.Cmd, *strings.Builder) {
	t.Helper()
	_, file := siteSQLiteFile(t)
	command := exec.Command(os.Args[0], "-test.run=^TestSiteMainProcess$")
	command.Env = append(os.Environ(), "SITE_MAIN_SCENARIO="+scenario, "SITE_MAIN_DATABASE="+file)
	var stderr strings.Builder
	command.Stderr = &stderr
	return command, &stderr
}

func TestSiteMainReturns1AndPrintsTheError(t *testing.T) {
	for scenario, message := range map[string]string{
		"settings":  "SESSION_SECRET is required",
		"arguments": "at most one argument",
	} {
		command, stderr := siteMainCommand(t, scenario)
		err := command.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), message) {
			t.Errorf("%s: %v, stderr %q", scenario, err, stderr.String())
		}
	}
}

func TestSiteMainReturns0AfterASignal(t *testing.T) {
	for name, signal := range map[string]os.Signal{"SIGINT": os.Interrupt, "SIGTERM": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			command, stderr := siteMainCommand(t, "serve")
			stdout, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			reader := bufio.NewReader(stdout)
			line, err := reader.ReadString('\n')
			if !strings.HasPrefix(line, "Listening on http://127.0.0.1:") {
				_ = command.Process.Kill()
				t.Fatalf("first line %q, %v, stderr %q", line, err, stderr.String())
			}
			if err := command.Process.Signal(signal); err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, reader)
			if err := command.Wait(); err != nil {
				t.Errorf("exit: %v, stderr %q", err, stderr.String())
			}
		})
	}
}

func TestSiteMainReturns0ForASignalWhileStarting(t *testing.T) {
	command, stderr := siteMainCommand(t, "signal while starting")
	output, err := command.Output()
	if err != nil || stderr.String() != "" || strings.Contains(string(output), "Listening") {
		t.Errorf("exit: %v, output %q, stderr %q", err, output, stderr.String())
	}
}
