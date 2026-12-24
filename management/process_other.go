//go:build !unix

package management

import (
	"context"
	"io"
	"os"
	"os/exec"
	"os/signal"
)

func runAttached(ctx context.Context, command *exec.Cmd) error {
	return runProgram(ctx, command, command.Stdin)
}

// runProgram runs command and waits for it. Ctrl-C reaches every program of the
// console, so it is not forwarded: the caller waits for the program to end.
func runProgram(ctx context.Context, command *exec.Cmd, _ io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if err := command.Start(); err != nil {
		return err
	}
	waited := make(chan error, 1)
	go func() {
		waited <- command.Wait()
	}()
	interrupted := false
	for {
		select {
		case err := <-waited:
			signal.Stop(interrupts)
			select {
			case <-interrupts:
				interrupted = true
			default:
			}
			attached := attachmentFrom(ctx)
			// The database shell lives through Ctrl-C and reports for itself.
			if !interrupted || attached.shell && command.Stdin != nil {
				return err
			}
			attached.status.CompareAndSwap(0, ExitCanceled)
			return &forwardedSignalError{code: ExitCanceled, err: err}
		case <-interrupts:
			interrupted = true
		case <-ctx.Done():
			_ = command.Process.Kill()
			<-waited
			return ctx.Err()
		}
	}
}

func processExitCode(exitErr *exec.ExitError) int {
	return exitErr.ExitCode()
}
