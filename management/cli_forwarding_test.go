//go:build unix

package management

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bon5co/godjango/migrations"
	gdproject "github.com/bon5co/godjango/project"
)

// cliRecorder is a program that says who and where it is, waits for a signal and
// says which one arrived. CLI_RECORDER_SPAWN makes it start a second copy of
// itself, CLI_RECORDER_STATUS is what it exits with, and CLI_RECORDER_DIE lets
// the signal kill it after it has been reported.
const cliRecorder = `package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	received := make(chan os.Signal, 8)
	signal.Notify(received, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	role := "program"
	if os.Getenv("CLI_RECORDER_CHILD") != "" {
		role = "child"
	}
	var child *exec.Cmd
	if role == "program" && os.Getenv("CLI_RECORDER_SPAWN") != "" {
		child = exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "CLI_RECORDER_CHILD=1")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			panic(err)
		}
	}
	fmt.Println("ready", role, os.Getpid(), syscall.Getpgrp(), os.Args[1:])
	select {
	case got := <-received:
		fmt.Println("got", role, got)
		if os.Getenv("CLI_RECORDER_DIE") != "" {
			signal.Reset(got)
			_ = syscall.Kill(os.Getpid(), got.(syscall.Signal))
			select {}
		}
	case <-time.After(10 * time.Minute):
		os.Exit(99)
	}
	if child != nil {
		_ = child.Wait()
	}
	status, _ := strconv.Atoi(os.Getenv("CLI_RECORDER_STATUS"))
	os.Exit(status)
}
`

// cliPatience bounds a wait that only fails when something is wrong. It covers
// the compiling of a program. cliDelivery bounds a wait that follows a signal,
// when everything has been compiled.
const (
	cliPatience = 5 * time.Minute
	cliDelivery = time.Minute
)

// cliKeepIgnored makes a helper inherit the signals this process ignores.
const cliKeepIgnored = "CLI_KEEP_IGNORED=1"

func cliRecorderProject(t *testing.T, programs ...string) string {
	t.Helper()
	files := map[string]string{}
	for _, program := range programs {
		files[program+"/main.go"] = cliRecorder
	}
	return newFixtureProject(t, "example.com/shelf", files)
}

// cliProcess is a copy of this test binary playing the command line.
type cliProcess struct {
	command *exec.Cmd
	input   io.WriteCloser
	stderr  *bytes.Buffer
	exited  chan error

	mutex    sync.Mutex
	output   strings.Builder
	changed  chan struct{}
	patience time.Duration
}

func (process *cliProcess) Write(part []byte) (int, error) {
	process.mutex.Lock()
	defer process.mutex.Unlock()
	process.output.Write(part)
	close(process.changed)
	process.changed = make(chan struct{})
	return len(part), nil
}

func (process *cliProcess) snapshot() (string, <-chan struct{}) {
	process.mutex.Lock()
	defer process.mutex.Unlock()
	return process.output.String(), process.changed
}

// cliStart runs TestCLIHelperProcess in a new process.
func cliStart(t *testing.T, mode, root string, args []string, environment ...string) *cliProcess {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^TestCLIHelperProcess$", "-test.timeout=20m")
	command.Env = append(os.Environ(),
		"CLI_HELPER="+mode,
		"CLI_HELPER_ROOT="+root,
		"CLI_HELPER_ARGS="+strings.Join(args, "\n"),
	)
	command.Env = append(command.Env, environment...)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.WaitDelay = 30 * time.Second
	process := &cliProcess{
		command:  command,
		stderr:   &bytes.Buffer{},
		exited:   make(chan error, 1),
		changed:  make(chan struct{}),
		patience: cliPatience,
	}
	command.Stdout = process
	command.Stderr = process.stderr
	input, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	process.input = input
	// A test run in the background may ignore these, which a child inherits
	// unless they are caught here while it starts.
	caught := make(chan os.Signal, 1)
	if !slices.Contains(environment, cliKeepIgnored) {
		signal.Notify(caught, os.Interrupt, syscall.SIGHUP)
	}
	err = command.Start()
	signal.Stop(caught)
	if err != nil {
		t.Fatal(err)
	}
	go func() { process.exited <- command.Wait() }()
	t.Cleanup(func() {
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		// The programs it started have groups of their own.
		output, _ := process.snapshot()
		for _, line := range strings.Split(output, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[0] != "ready" {
				continue
			}
			if pid, err := strconv.Atoi(fields[2]); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	return process
}

// await returns the first line of the output that holds text.
func (process *cliProcess) await(t *testing.T, text string) string {
	t.Helper()
	deadline := time.After(process.patience)
	for {
		output, changed := process.snapshot()
		if at := strings.Index(output, text); at >= 0 {
			start := strings.LastIndexByte(output[:at], '\n') + 1
			line, _, _ := strings.Cut(output[start:], "\n")
			return line
		}
		select {
		case <-changed:
		case err := <-process.exited:
			process.exited <- err
			if output, _ := process.snapshot(); !strings.Contains(output, text) {
				t.Fatalf("ended (%v) without %q; output %q, errors %q", err, text, output, process.stderr)
			}
		case <-deadline:
			t.Fatalf("no %q in %q, errors %q", text, output, process.stderr)
		}
	}
}

func (process *cliProcess) signal(t *testing.T, sent syscall.Signal) {
	t.Helper()
	if err := process.command.Process.Signal(sent); err != nil {
		t.Fatal(err)
	}
	process.patience = cliDelivery
}

// status is the exit status, or minus the number of the signal that killed it.
func (process *cliProcess) status(t *testing.T) int {
	t.Helper()
	select {
	case err := <-process.exited:
		process.exited <- err
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			status := exitErr.Sys().(syscall.WaitStatus)
			if status.Signaled() {
				return -int(status.Signal())
			}
			return status.ExitStatus()
		}
		if err != nil {
			t.Fatalf("wait: %v", err)
		}
		return 0
	case <-time.After(process.patience):
		output, _ := process.snapshot()
		t.Fatalf("still running; output %q, errors %q", output, process.stderr)
		return 0
	}
}

type cliCheckApp struct{ run func(context.Context) error }

func (cliCheckApp) Name() string { return "library" }
func (app cliCheckApp) Checks() []gdproject.Check {
	return []gdproject.Check{{Name: "slow", Run: app.run}}
}

type cliMigrations struct{ block func(context.Context) error }

func (manager cliMigrations) Apply(ctx context.Context) ([]string, error) {
	return nil, manager.block(ctx)
}

func (manager cliMigrations) Status(ctx context.Context) ([]migrations.Status, error) {
	return nil, manager.block(ctx)
}

// cliHelperOptions is a project whose commands wait until they are cancelled.
func cliHelperOptions(root string) ProjectOptions {
	untilCancelled := func(ctx context.Context) error {
		fmt.Println("waiting")
		<-ctx.Done()
		fmt.Println("cancelled")
		return ctx.Err()
	}
	configured, err := gdproject.New(commandSettings{}, cliCheckApp{run: untilCancelled})
	if err != nil {
		panic(err)
	}
	custom := func(name string, result func(context.Context) error) Command {
		return Command{Name: name, Run: func(ctx context.Context, _ []string, _ Streams) error {
			return result(ctx)
		}}
	}
	after := func(result error) func(context.Context) error {
		return func(ctx context.Context) error {
			_ = untilCancelled(ctx)
			return result
		}
	}
	return ProjectOptions{
		Project:          configured,
		WorkingDirectory: root,
		Services: ProjectServices{
			Migrations: func(context.Context) (MigrationManager, func() error, error) {
				closer := func() error { fmt.Println("closed"); return nil }
				return cliMigrations{block: untilCancelled}, closer, nil
			},
			Users: func(context.Context) (UserManager, func() error, error) {
				return &fakeUserManager{}, nil, nil
			},
			RunServer: func(ctx context.Context, args []string, streams Streams) error {
				return RunDevelopmentServer(ctx, 0, args, streams)
			},
			DatabaseShell: func(ctx context.Context, args []string, streams Streams) error {
				return RunDatabaseShellForDriver(ctx, "sqlite", "sqlite:"+filepath.Join(root, "db.sqlite"), args, streams)
			},
		},
		Commands: []Command{
			custom("wait", untilCancelled),
			custom("wait-nil", after(nil)),
			custom("wait-other", after(fs.ErrClosed)),
			custom("wait-chosen", after(&ExitError{Code: 7, Err: fs.ErrClosed})),
			custom("deaf", func(ctx context.Context) error {
				_ = untilCancelled(ctx)
				<-time.After(cliPatience)
				return nil
			}),
			// Echo is switched off and the command does not look at its context.
			custom("deaf-without-echo", func(ctx context.Context) error {
				stty := exec.Command("stty", "-echo")
				stty.Stdin = os.Stdin
				if err := stty.Run(); err != nil {
					return err
				}
				fmt.Println("echo off")
				<-ctx.Done()
				fmt.Println("cancelled")
				<-time.After(cliPatience)
				return nil
			}),
		},
	}
}

// cliAnnouncedReader says when it is first asked for input.
type cliAnnouncedReader struct {
	source io.Reader
	once   sync.Once
}

func (reader *cliAnnouncedReader) Read(part []byte) (int, error) {
	reader.once.Do(func() { fmt.Println("reading") })
	return reader.source.Read(part)
}

// TestCLIHelperProcess is the body of the processes cliStart runs.
func TestCLIHelperProcess(t *testing.T) {
	mode := os.Getenv("CLI_HELPER")
	if mode == "" {
		return
	}
	root := os.Getenv("CLI_HELPER_ROOT")
	args := strings.Split(os.Getenv("CLI_HELPER_ARGS"), "\n")
	streams := Streams{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
	if root != "" {
		t.Chdir(root)
	}
	switch mode {
	case "global":
		os.Exit(ExecuteGlobal(context.Background(), args,
			GlobalOptions{Version: "v1.0.0", WorkingDirectory: root}, streams))
	case "project":
		os.Exit(ExecuteProject(context.Background(), args, cliHelperOptions(root), streams))
	case "project-announced-input":
		streams.In = &cliAnnouncedReader{source: os.Stdin}
		os.Exit(ExecuteProject(context.Background(), args, cliHelperOptions(root), streams))
	case "project-then-wait":
		options := cliHelperOptions(root)
		options.Commands = []Command{{Name: "quick", Run: func(context.Context, []string, Streams) error {
			return nil
		}}}
		status := ExecuteProject(context.Background(), []string{"quick"}, options, streams)
		fmt.Println("returned", status)
		<-time.After(cliPatience)
		os.Exit(99)
	}
}

var cliForwarded = []struct {
	signal syscall.Signal
	name   string
	status int
}{
	{syscall.SIGINT, "interrupt", 130},
	{syscall.SIGTERM, "terminated", 143},
	{syscall.SIGHUP, "hangup", 129},
}

func cliProgramGroup(t *testing.T, ready string) (pid, group int) {
	t.Helper()
	if _, err := fmt.Sscan(strings.Join(strings.Fields(ready)[2:4], " "), &pid, &group); err != nil {
		t.Fatalf("%q: %v", ready, err)
	}
	return pid, group
}

// Without a terminal the program has a process group of its own, and a signal
// sent to the command line alone reaches the whole of it.
func TestCLIForwardsSignalsToTheProgram(t *testing.T) {
	root := cliRecorderProject(t, "cmd/manage")
	for _, forwarded := range cliForwarded {
		t.Run(forwarded.name, func(t *testing.T) {
			process := cliStart(t, "global", root, []string{"importcatalog"}, "CLI_RECORDER_SPAWN=1")
			program := process.await(t, "ready program")
			child := process.await(t, "ready child")
			pid, group := cliProgramGroup(t, program)
			_, childGroup := cliProgramGroup(t, child)
			if group != pid || childGroup != group {
				t.Fatalf("program %d is in group %d, its child in %d; want a group of their own", pid, group, childGroup)
			}
			process.signal(t, forwarded.signal)
			process.await(t, "got program "+forwarded.name)
			process.await(t, "got child "+forwarded.name)
			if status := process.status(t); status != forwarded.status {
				t.Fatalf("status = %d, want %d; errors %q", status, forwarded.status, process.stderr)
			}
			if process.stderr.Len() != 0 {
				t.Fatalf("the command line printed %q", process.stderr)
			}
		})
	}
}

// The project's command line forwards to the server in the same way.
func TestCLIForwardsSignalsFromTheProjectCommandToTheServer(t *testing.T) {
	root := cliRecorderProject(t, "cmd/server")
	for _, forwarded := range cliForwarded {
		t.Run(forwarded.name, func(t *testing.T) {
			process := cliStart(t, "project", root, []string{"runserver"})
			ready := process.await(t, "ready program")
			if !strings.HasSuffix(ready, "[127.0.0.1:8000]") {
				t.Fatalf("server started as %q", ready)
			}
			process.signal(t, forwarded.signal)
			process.await(t, "got program "+forwarded.name)
			if status := process.status(t); status != forwarded.status {
				t.Fatalf("status = %d, want %d; errors %q", status, forwarded.status, process.stderr)
			}
			if process.stderr.Len() != 0 {
				t.Fatalf("the command line printed %q", process.stderr)
			}
		})
	}
}

// cliFakeShell puts the recorder on the path under the name of sqlite3.
func cliFakeShell(t *testing.T) string {
	t.Helper()
	root := cliRecorderProject(t, "cmd/shell")
	directory := t.TempDir()
	runGo(t, root, "build", "-buildvcs=false", "-o", filepath.Join(directory, "sqlite3"), "./cmd/shell")
	return "PATH=" + directory + string(os.PathListSeparator) + os.Getenv("PATH")
}

// The database shell lives through Ctrl-C, so its own status counts, and 130
// only when the signal ended it.
func TestCLIDatabaseShellReturnsItsOwnStatus(t *testing.T) {
	path := cliFakeShell(t)
	for _, test := range []struct {
		name        string
		signal      syscall.Signal
		environment []string
		status      int
	}{
		{name: "lives through an interrupt", signal: syscall.SIGINT, environment: []string{"CLI_RECORDER_STATUS=5"}, status: 5},
		{name: "succeeds after an interrupt", signal: syscall.SIGINT, status: 0},
		{name: "ended by an interrupt", signal: syscall.SIGINT, environment: []string{"CLI_RECORDER_DIE=1"}, status: 130},
		{name: "terminated", signal: syscall.SIGTERM, status: 143},
		{name: "hung up", signal: syscall.SIGHUP, environment: []string{"CLI_RECORDER_STATUS=5"}, status: 129},
	} {
		t.Run(test.name, func(t *testing.T) {
			process := cliStart(t, "project", t.TempDir(), []string{"dbshell"},
				append(test.environment, path)...)
			process.await(t, "ready program")
			process.signal(t, test.signal)
			if status := process.status(t); status != test.status {
				t.Fatalf("status = %d, want %d; errors %q", status, test.status, process.stderr)
			}
		})
	}
	// The installed command passes on what the project command returns.
	t.Run("through the installed command", func(t *testing.T) {
		root := cliRecorderProject(t, "cmd/manage")
		process := cliStart(t, "global", root, []string{"dbshell"}, "CLI_RECORDER_STATUS=5")
		process.await(t, "ready program")
		process.signal(t, syscall.SIGINT)
		if status := process.status(t); status != 5 {
			t.Fatalf("status = %d, want 5; errors %q", status, process.stderr)
		}
		if process.stderr.Len() != 0 {
			t.Fatalf("the command line printed %q", process.stderr)
		}
	})
}
