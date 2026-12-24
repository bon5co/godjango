//go:build unix

package management

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Commands that run in the project's own process are cancelled by the signal,
// release what they hold and exit with 128 plus its number.
func TestCLISignalsCancelCommandsInTheProjectProcess(t *testing.T) {
	for _, test := range []struct {
		args    []string
		ready   string
		ends    []string
		signals syscall.Signal
		status  int
	}{
		{args: []string{"migrate"}, ready: "waiting", ends: []string{"cancelled", "closed"}, signals: syscall.SIGINT, status: 130},
		{args: []string{"migrate"}, ready: "waiting", ends: []string{"cancelled", "closed"}, signals: syscall.SIGTERM, status: 143},
		{args: []string{"migrationstatus"}, ready: "waiting", ends: []string{"cancelled", "closed"}, signals: syscall.SIGHUP, status: 129},
		{args: []string{"check"}, ready: "waiting", ends: []string{"cancelled"}, signals: syscall.SIGTERM, status: 143},
		{args: []string{"wait"}, ready: "waiting", ends: []string{"cancelled"}, signals: syscall.SIGINT, status: 130},
		{args: []string{"wait"}, ready: "waiting", ends: []string{"cancelled"}, signals: syscall.SIGHUP, status: 129},
		{args: []string{"createsuperuser"}, ready: "Username: ", signals: syscall.SIGINT, status: 130},
		{args: []string{"createsuperuser", "--username", "root"}, ready: "Email address: ", signals: syscall.SIGTERM, status: 143},
	} {
		t.Run(strings.Join(test.args, " ")+" "+test.signals.String(), func(t *testing.T) {
			process := cliStart(t, "project", t.TempDir(), test.args)
			process.await(t, test.ready)
			process.signal(t, test.signals)
			for _, end := range test.ends {
				process.await(t, end)
			}
			if status := process.status(t); status != test.status {
				t.Fatalf("status = %d, want %d; errors %q", status, test.status, process.stderr)
			}
			if process.stderr.Len() != 0 {
				t.Fatalf("the command printed %q", process.stderr)
			}
		})
	}
}

// Without a terminal a password is read from the standard input, and waiting for
// it ends like everything else.
func TestCLISignalEndsAWaitForThePasswordOnStandardInput(t *testing.T) {
	process := cliStart(t, "project-announced-input", t.TempDir(),
		[]string{"changepassword", "alice", "--password-stdin"})
	process.await(t, "reading")
	process.signal(t, syscall.SIGINT)
	if status := process.status(t); status != 130 {
		t.Fatalf("status = %d, want 130; errors %q", status, process.stderr)
	}
}

func TestCLIExitStatusAfterASignal(t *testing.T) {
	for _, test := range []struct {
		command string
		status  int
		printed string
	}{
		{command: "wait", status: 143},
		{command: "wait-nil", status: 143},
		{command: "wait-other", status: 143, printed: "file already closed"},
		// A command that chose its status keeps it.
		{command: "wait-chosen", status: 7, printed: "status 7"},
	} {
		t.Run(test.command, func(t *testing.T) {
			process := cliStart(t, "project", t.TempDir(), []string{test.command})
			process.await(t, "waiting")
			process.signal(t, syscall.SIGTERM)
			if status := process.status(t); status != test.status {
				t.Fatalf("status = %d, want %d; errors %q", status, test.status, process.stderr)
			}
			if printed := process.stderr.String(); test.printed == "" && printed != "" ||
				!strings.Contains(printed, test.printed) {
				t.Fatalf("errors = %q, want %q", printed, test.printed)
			}
		})
	}
}

func TestCLISecondSignalEndsTheProcess(t *testing.T) {
	process := cliStart(t, "project", t.TempDir(), []string{"deaf"})
	process.await(t, "waiting")
	process.signal(t, syscall.SIGTERM)
	process.await(t, "cancelled")
	// The rule is about time: more than a second has to pass since the first.
	time.Sleep(repeatWindow + 100*time.Millisecond)
	process.signal(t, syscall.SIGINT)
	if status := process.status(t); status != 130 {
		t.Fatalf("status = %d, want 130; errors %q", status, process.stderr)
	}
}

// A terminal that hangs up signals every process of the job, and the parent
// forwards it as well: within a second the two are one.
func TestCLISameSignalTwiceWithinASecondIsOne(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := start
	cancelled, ended := 0, []int{}
	watch := &interruptWatch{
		cancel: func() { cancelled++ },
		now:    func() time.Time { return now },
		end:    func(status int) { ended = append(ended, status) },
	}
	watch.receive(syscall.SIGHUP)
	if watch.status != 129 || cancelled != 1 {
		t.Fatalf("after the first signal: status %d, cancelled %d times", watch.status, cancelled)
	}
	for _, after := range []time.Duration{0, time.Millisecond, time.Second} {
		now = start.Add(after)
		watch.receive(syscall.SIGHUP)
		watch.receive(syscall.SIGINT)
		if len(ended) != 0 || cancelled != 1 {
			t.Fatalf("%s after the first signal: ended %v, cancelled %d times", after, ended, cancelled)
		}
	}
	now = start.Add(time.Second + time.Nanosecond)
	watch.receive(syscall.SIGTERM)
	if len(ended) != 1 || ended[0] != 143 || watch.status != 129 {
		t.Fatalf("after more than a second: ended %v, status %d", ended, watch.status)
	}
}

// A process started to ignore a signal, as under nohup, goes on ignoring it.
func TestCLIIgnoredSignalStaysIgnored(t *testing.T) {
	signal.Ignore(syscall.SIGHUP)
	defer signal.Reset(syscall.SIGHUP)
	process := cliStart(t, "project", t.TempDir(), []string{"wait"}, cliKeepIgnored)
	process.await(t, "waiting")
	process.signal(t, syscall.SIGHUP)
	process.signal(t, syscall.SIGTERM)
	if status := process.status(t); status != 143 {
		t.Fatalf("status = %d, want 143; errors %q", status, process.stderr)
	}
}

// ExecuteProject hands the signals back: afterwards they act as they did before.
func TestCLISignalHandlingEndsWithTheCommand(t *testing.T) {
	process := cliStart(t, "project-then-wait", t.TempDir(), nil)
	process.await(t, "returned 0")
	process.signal(t, syscall.SIGTERM)
	if status := process.status(t); status != -int(syscall.SIGTERM) {
		t.Fatalf("status = %d, want the signal to have killed the process", status)
	}
}

// An interrupted startproject cancels what it is doing and ends with the status
// of the signal.
func TestCLIInterruptedStartProject(t *testing.T) {
	tools := t.TempDir()
	reached := filepath.Join(tools, "reached")
	if err := syscall.Mkfifo(reached, 0o600); err != nil {
		t.Fatal(err)
	}
	// A go that says it was called and then takes its time.
	script := "#!/bin/sh\necho tidy > \"" + reached + "\"\nexec sleep 600\n"
	if err := os.WriteFile(filepath.Join(tools, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliPatience)
	defer cancel()
	parent := t.TempDir()
	process := cliStart(t, "global", parent, []string{"startproject", "bookshelf"},
		"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	called := make(chan error, 1)
	go func() {
		_, err := os.ReadFile(reached)
		called <- err
	}()
	select {
	case err := <-called:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatalf("go was not called; errors %q", process.stderr)
	}
	process.signal(t, syscall.SIGINT)
	if status := process.status(t); status != 130 {
		t.Fatalf("status = %d, want 130; errors %q", status, process.stderr)
	}
	if process.stderr.Len() != 0 {
		t.Fatalf("the command printed %q", process.stderr)
	}
}
