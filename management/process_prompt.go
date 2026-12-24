package management

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

// awaitInput returns what read returns, or the error of ctx as soon as ctx ends.
// A read that is given up stays blocked until the process ends.
func awaitInput(ctx context.Context, read func() (string, error)) (string, error) {
	type answer struct {
		line string
		err  error
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	answered := make(chan answer, 1)
	go func() {
		line, err := read()
		answered <- answer{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case got := <-answered:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return got.line, got.err
	}
}

// readLine reads up to the end of one line and nothing after it.
func readLine(input io.Reader) (string, error) {
	var line []byte
	var next [1]byte
	for {
		count, err := input.Read(next[:])
		if count == 1 {
			if next[0] == '\n' {
				return strings.TrimSuffix(string(line), "\r"), nil
			}
			line = append(line, next[0])
			continue
		}
		if errors.Is(err, io.EOF) && len(line) > 0 {
			return strings.TrimSuffix(string(line), "\r"), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// scanLine reads the next line of input, and reports ended when there is none.
func scanLine(ctx context.Context, input io.Reader, ended string) (string, error) {
	return awaitInput(ctx, func() (string, error) {
		scanner := bufio.NewScanner(input)
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return "", err
			}
			return "", errors.New(ended)
		}
		return strings.TrimSuffix(scanner.Text(), "\r"), nil
	})
}

func promptLine(ctx context.Context, streams Streams, prompt string) (string, error) {
	_, _ = fmt.Fprint(streams.Out, prompt)
	line, err := scanLine(ctx, streams.In, "godjango: interactive input ended")
	if err != nil {
		if ctx.Err() != nil {
			_, _ = fmt.Fprintln(streams.Out)
		}
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// readTerminalPassword asks for a line that is not shown. However it returns,
// the terminal echoes again.
func readTerminalPassword(
	ctx context.Context,
	terminal *os.File,
	output io.Writer,
	prompt string,
) (string, error) {
	// Ctrl-\ would end the process with the echo still off.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGQUIT)
	defer signal.Stop(quit)
	asking, abandon := context.WithCancelCause(ctx)
	defer abandon(nil)
	go func() {
		select {
		case <-quit:
			abandon(&forwardedSignalError{code: 128 + int(syscall.SIGQUIT)})
		case <-asking.Done():
		}
	}()

	read, restore, err := hideInput(terminal)
	if err != nil {
		return "", err
	}
	defer restore()
	_, _ = fmt.Fprint(output, prompt)
	password, err := awaitInput(asking, read)
	_, _ = fmt.Fprintln(output)
	var quitting *forwardedSignalError
	if errors.As(context.Cause(asking), &quitting) {
		return "", quitting
	}
	return password, err
}
