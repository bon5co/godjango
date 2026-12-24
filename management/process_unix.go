//go:build unix

package management

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/term"
)

func runAttached(ctx context.Context, command *exec.Cmd) error {
	return runProgram(ctx, command, command.Stdin)
}

// runProgram runs command and waits for it. input is the standard input of the
// command line, which decides where the program runs, whether or not the program
// reads it itself.
//
// When input is a terminal the program stays in the process group of its caller.
// That group is the job of the shell: the program can read the terminal, and
// Ctrl-C, Ctrl-\ and Ctrl-Z reach every process of it, so they are not
// forwarded. SIGTERM and SIGHUP go to the program alone.
//
// Otherwise the program gets a process group of its own, and SIGINT, SIGTERM
// and SIGHUP are forwarded to that group.
func runProgram(ctx context.Context, command *exec.Cmd, input io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	terminal, interactive := terminalInput(input)
	watched := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	var modes *term.State
	if interactive {
		watched = append(watched, syscall.SIGQUIT)
		modes, _ = term.GetState(int(terminal.Fd()))
	} else {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	received := make(chan os.Signal, 8)
	signal.Notify(received, watched...)
	defer signal.Stop(received)

	if err := command.Start(); err != nil {
		return err
	}
	waited := make(chan error, 1)
	go func() {
		waited <- command.Wait()
	}()

	send := func(sent syscall.Signal) {
		if interactive {
			_ = command.Process.Signal(sent)
			return
		}
		if err := syscall.Kill(-command.Process.Pid, sent); err != nil {
			_ = command.Process.Kill()
		}
	}
	attached := attachmentFrom(ctx)
	// The database shell lives through Ctrl-C, which cancels a line or a
	// statement there. It ends the command only when it ended the program.
	shell := attached.shell && command.Stdin != nil
	var ending syscall.Signal
	pressed := false // whether Ctrl-C or Ctrl-\ arrived
	handle := func(value os.Signal) {
		got, ok := value.(syscall.Signal)
		if !ok {
			got = syscall.SIGINT
		}
		key := got == syscall.SIGINT || got == syscall.SIGQUIT
		pressed = pressed || key
		// From a terminal, the keys reach the program without help.
		if !interactive || !key {
			send(got)
		}
		if ending == 0 && !(shell && key) {
			ending = got
		}
	}
	// drain takes what arrived before the program ended. Stop returns once every
	// signal the process has received is in the channel.
	drain := func() {
		signal.Stop(received)
		for {
			select {
			case value := <-received:
				handle(value)
			default:
				return
			}
		}
	}
	// A program that Ctrl-C ended at a prompt of its own may have left the echo
	// of the terminal off. A job in the background leaves the terminal alone.
	restore := func() {
		if pressed && modes != nil && terminalForeground(int(terminal.Fd())) {
			_ = term.Restore(int(terminal.Fd()), modes)
		}
	}

	for {
		select {
		case err := <-waited:
			drain()
			killed := endedBy(err)
			if ending == 0 && pressed && (killed == syscall.SIGINT || killed == syscall.SIGQUIT) {
				ending = killed
			}
			if err != nil {
				restore()
			}
			if ending == 0 {
				return err
			}
			status := 128 + int(ending)
			attached.status.CompareAndSwap(0, int32(status))
			return &forwardedSignalError{code: status, err: err}
		case value := <-received:
			handle(value)
		case <-ctx.Done():
			send(syscall.SIGTERM)
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-waited:
				timer.Stop()
			case <-timer.C:
				if interactive {
					_ = command.Process.Kill()
				} else {
					send(syscall.SIGKILL)
				}
				<-waited
			}
			drain()
			restore()
			return ctx.Err()
		}
	}
}

// endedBy returns the signal that killed the program, or 0.
func endedBy(err error) syscall.Signal {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return 0
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0
	}
	return status.Signal()
}

func processExitCode(exitErr *exec.ExitError) int {
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return exitErr.ExitCode()
}
