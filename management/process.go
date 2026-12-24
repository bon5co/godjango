package management

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"

	"golang.org/x/term"
)

type forwardedSignalError struct {
	code int
	err  error
}

func (err *forwardedSignalError) Error() string {
	if err.err == nil {
		return fmt.Sprintf("godjango: command interrupted with status %d", err.code)
	}
	return fmt.Sprintf("godjango: command interrupted with status %d: %v", err.code, err.err)
}

func (err *forwardedSignalError) Unwrap() error {
	return err.err
}

func forwardedExitCode(err error) (int, bool) {
	signalErr, ok := err.(*forwardedSignalError)
	if !ok {
		return 0, false
	}
	return signalErr.code, true
}

// terminalInput returns the terminal that input reads from, when it is one.
func terminalInput(input io.Reader) (*os.File, bool) {
	file, ok := input.(*os.File)
	if !ok || file == nil || !term.IsTerminal(int(file.Fd())) {
		return nil, false
	}
	return file, true
}

// attachment is what one command knows about the programs it runs.
type attachment struct {
	// shell marks the database shell, where Ctrl-C at the terminal is a key of
	// the program: it cancels a line, and the program goes on.
	shell bool
	// status is 128 plus the number of the signal that ended a run, or 0.
	status atomic.Int32
}

type attachmentKey struct{}

func withAttachment(ctx context.Context, command string) (context.Context, *attachment) {
	attached := &attachment{shell: command == "dbshell"}
	return context.WithValue(ctx, attachmentKey{}, attached), attached
}

func attachmentFrom(ctx context.Context) *attachment {
	if attached, ok := ctx.Value(attachmentKey{}).(*attachment); ok {
		return attached
	}
	return &attachment{}
}
