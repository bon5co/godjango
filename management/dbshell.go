package management

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

func RunDatabaseShell(
	ctx context.Context,
	dsn string,
	args []string,
	streams Streams,
) error {
	return RunDatabaseShellForDriver(ctx, "postgres", dsn, args, streams)
}

func RunDatabaseShellForDriver(
	ctx context.Context,
	driver string,
	dsn string,
	args []string,
	streams Streams,
) error {
	if dsn == "" {
		return errors.New("godjango dbshell: database URL is required")
	}
	if driver != "postgres" && driver != "sqlite" {
		return fmt.Errorf("godjango dbshell: unsupported driver %q", driver)
	}
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	program := "psql"
	var connection, password string
	var err error
	if driver == "sqlite" {
		program = "sqlite3"
		connection, err = sqliteShellDatabase(dsn)
	} else {
		connection, password, err = psqlConnection(dsn)
	}
	if err != nil {
		return fmt.Errorf("godjango dbshell: %w", err)
	}
	tool, err := exec.LookPath(program)
	if err != nil {
		return fmt.Errorf("godjango dbshell: install %s: %w", program, err)
	}
	commandArgs := args
	// An address that held nothing but a password leaves psql its defaults.
	if connection != "" {
		commandArgs = append([]string{connection}, args...)
	}
	command := exec.Command(tool, commandArgs...)
	command.Env = os.Environ()
	if password != "" {
		// Arguments can be read by every user of the machine.
		command.Env = append(command.Env, "PGPASSWORD="+password)
	}
	streams = streams.withDefaults()
	command.Stdin = streams.In
	command.Stdout = streams.Out
	command.Stderr = streams.Err
	err = runAttached(ctx, command)
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if code, forwarded := forwardedExitCode(err); forwarded {
		return &ExitError{Code: code, Err: fmt.Errorf("%s interrupted", program)}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Code: processExitCode(exitErr), Err: fmt.Errorf("%s failed", program)}
	}
	return err
}
