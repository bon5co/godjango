//go:build unix

package management

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// lateGo is a go on the PATH that starts a program of its own, as go mod tidy
// starts git. Every process of it holds a named pipe open, so the pipe ends
// when all of them have.
type lateGo struct {
	directory string
	// started receives the process id of the program go started.
	started chan int
	// ended is closed when neither go nor its program is left.
	ended chan struct{}
}

// lateFakeGo writes that go. before runs ahead of starting the program, after
// runs behind it.
func lateFakeGo(t *testing.T, before, after string) lateGo {
	t.Helper()
	sleeper, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	alive := filepath.Join(directory, "alive")
	if err := syscall.Mkfifo(alive, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec 3>'" + alive + "'\n" + before + "\n'" + sleeper + "' 600 &\necho $! >&3\n" + after + "\n"
	if err := os.WriteFile(filepath.Join(directory, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := lateGo{directory: directory, started: make(chan int, 1), ended: make(chan struct{})}
	go func() {
		pipe, err := os.Open(alive)
		if err != nil {
			return
		}
		defer pipe.Close()
		reader := bufio.NewReader(pipe)
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		program, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil {
			return
		}
		fake.started <- program
		if _, err := io.Copy(io.Discard, reader); err == nil {
			close(fake.ended)
		}
	}()
	return fake
}

func (fake lateGo) path() string {
	return fake.directory + string(os.PathListSeparator) + os.Getenv("PATH")
}

// await returns the program go started, and kills it when the test ends.
func (fake lateGo) await(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cliDelivery)
	defer cancel()
	select {
	case program := <-fake.started:
		t.Cleanup(func() {
			select {
			case <-fake.ended:
			default:
				_ = syscall.Kill(program, syscall.SIGKILL)
			}
		})
	case <-ctx.Done():
		t.Fatal("go did not start its program")
	}
}

func (fake lateGo) awaitEnd(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cliDelivery)
	defer cancel()
	select {
	case <-fake.ended:
	case <-ctx.Done():
		t.Fatal("what go started is still running")
	}
}

// lateStartProject runs StartProject beside the test.
func lateStartProject(ctx context.Context, parent string) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := (Scaffolder{FrameworkVersion: "v1.0.0"}).StartProject(ctx, parent, "bookshelf")
		done <- err
	}()
	return done
}

func lateAwaitReturn(t *testing.T, done <-chan error) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cliDelivery)
	defer cancel()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		t.Fatal("StartProject does not return")
		return nil
	}
}

func lateNoProject(t *testing.T, parent string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(parent, "bookshelf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the project directory is left: %v", err)
	}
}

func TestInterruptedStartProjectEndsWhatGoStarted(t *testing.T) {
	for _, test := range []struct{ name, before string }{
		{"programs that end when told", ""},
		{"programs that ignore being told", "trap '' TERM"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := lateFakeGo(t, test.before, "wait")
			t.Setenv("PATH", fake.path())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			parent := t.TempDir()
			done := lateStartProject(ctx, parent)
			fake.await(t)
			cancel()
			if err := lateAwaitReturn(t, done); !errors.Is(err, context.Canceled) {
				t.Errorf("StartProject = %v, want context.Canceled", err)
			}
			fake.awaitEnd(t)
			lateNoProject(t, parent)
		})
	}
}

// A program that go leaves behind holds the output of go open. The wait for it
// is bounded, and what go reported stands.
func TestInterruptedOrNotStartProjectDoesNotWaitForWhatGoLeftBehind(t *testing.T) {
	for _, test := range []struct {
		name, exit string
		fails      bool
	}{
		{"go succeeded", "exit 0", false},
		{"go failed", "echo no such module >&2; exit 1", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := lateFakeGo(t, "", test.exit)
			t.Setenv("PATH", fake.path())
			parent := t.TempDir()
			done := lateStartProject(context.Background(), parent)
			fake.await(t)
			err := lateAwaitReturn(t, done)
			if !test.fails {
				if err != nil {
					t.Fatalf("StartProject = %v", err)
				}
				if _, err := os.Stat(filepath.Join(parent, "bookshelf", "go.mod")); err != nil {
					t.Error(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "no such module") {
				t.Errorf("StartProject = %v, want the failure of go", err)
			}
			fake.awaitEnd(t)
			lateNoProject(t, parent)
		})
	}
}

// From the command line: each of the signals a shell sends ends go and what it
// started, removes the directory and prints nothing.
func TestSignalInterruptedStartProjectEndsWhatGoStarted(t *testing.T) {
	for _, test := range []struct {
		signal syscall.Signal
		status int
	}{
		{syscall.SIGINT, 130},
		{syscall.SIGTERM, 143},
		{syscall.SIGHUP, 129},
		{syscall.SIGQUIT, 131},
	} {
		t.Run(test.signal.String(), func(t *testing.T) {
			fake := lateFakeGo(t, "", "wait")
			parent := t.TempDir()
			process := cliStart(t, "global", parent, []string{"startproject", "bookshelf"}, "PATH="+fake.path())
			fake.await(t)
			process.signal(t, test.signal)
			if status := process.status(t); status != test.status {
				t.Errorf("status = %d, want %d; errors %q", status, test.status, process.stderr)
			}
			if process.stderr.Len() != 0 {
				t.Errorf("the command printed %q", process.stderr)
			}
			fake.awaitEnd(t)
			lateNoProject(t, parent)
		})
	}
}
