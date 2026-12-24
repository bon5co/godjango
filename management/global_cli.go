package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

const (
	ExitOK       = 0
	ExitFailure  = 1
	ExitUsage    = 2
	ExitCanceled = 130
)

type GlobalOptions struct {
	Version          string
	WorkingDirectory string
	FrameworkReplace string
}

// ExecuteGlobal runs the installed godjango command. Framework-global
// operations stay here; every project-aware operation is compiled from and
// delegated to the discovered project's cmd/manage program.
func ExecuteGlobal(ctx context.Context, args []string, options GlobalOptions, streams Streams) int {
	streams = streams.withDefaults()
	if len(args) == 0 || isHelp(args[0]) {
		_, _ = io.WriteString(streams.Out, globalHelp)
		return ExitOK
	}
	if args[0] == "--version" || args[0] == "version" {
		version := options.Version
		if version == "" {
			version = "(devel)"
		}
		_, _ = fmt.Fprintf(streams.Out, "godjango %s\n", version)
		return ExitOK
	}

	// A flag of runserver is answered before anything is compiled for it.
	if args[0] == "runserver" {
		if done, err := runServerFlags(args[1:], streams.Out); done {
			if err != nil {
				_, _ = fmt.Fprintln(streams.Err, err)
				return ExitUsage
			}
			return ExitOK
		}
	}

	workingDirectory := options.WorkingDirectory
	if workingDirectory == "" {
		var err error
		workingDirectory, err = os.Getwd()
		if err != nil {
			_, _ = fmt.Fprintln(streams.Err, err)
			return ExitFailure
		}
	}
	if args[0] == "startproject" {
		if slices.ContainsFunc(args[1:], func(argument string) bool { return argument == "--help" || argument == "-h" }) {
			_, _ = io.WriteString(streams.Out, startProjectHelp)
			return ExitOK
		}
		databaseName := "postgres"
		withOrgs := false
		var names []string
		// The flags may come in either order, before or after the name.
		valid := true
		for position := 1; position < len(args); position++ {
			switch args[position] {
			case "--db":
				if position+1 >= len(args) {
					valid = false
					break
				}
				position++
				databaseName = args[position]
			case "--orgs":
				withOrgs = true
			default:
				names = append(names, args[position])
			}
		}
		if !valid || len(names) != 1 || (databaseName != "postgres" && databaseName != "sqlite") {
			_, _ = fmt.Fprintln(streams.Err, startProjectUsage)
			return ExitUsage
		}
		scaffolder := Scaffolder{
			FrameworkVersion: options.Version,
			FrameworkReplace: options.FrameworkReplace,
			Database:         databaseName,
			Orgs:             withOrgs,
		}
		// An interrupt cancels the scaffolder, which then removes what it made.
		// SIGQUIT is one here: the programs go starts are not in the process
		// group of this one, so ending only this one would leave them running.
		caller := ctx
		ctx, watch := watchInterrupts(ctx, streams.In, syscall.SIGQUIT)
		defer watch.stop()
		root, err := scaffolder.StartProject(ctx, workingDirectory, names[0])
		interrupted := watch.stop()
		if err == nil {
			_, _ = fmt.Fprintf(streams.Out, "Created project %s\n", root)
		}
		if interrupted != 0 {
			return interrupted
		}
		if err == nil {
			return ExitOK
		}
		_, _ = fmt.Fprintln(streams.Err, err)
		var exitErr *ExitError
		switch {
		case errors.As(err, &exitErr):
			return exitErr.Code
		case !scaffoldIdentifier.MatchString(names[0]):
			return ExitUsage
		case errors.Is(caller.Err(), context.Canceled):
			return ExitCanceled
		default:
			return ExitFailure
		}
	}

	root, err := DiscoverProject(workingDirectory)
	if err != nil {
		_, _ = fmt.Fprintln(streams.Err, err)
		return ExitUsage
	}
	ctx, _ = withAttachment(ctx, args[0])
	return executeManager(ctx, root, args, streams)
}

func executeManager(ctx context.Context, root string, args []string, streams Streams) int {
	err := RunProjectProgram(ctx, root, "./cmd/manage", args, streams)
	if err == nil {
		return ExitOK
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code
	}
	return commandStatus(ctx, err, streams.Err)
}

// RunProjectProgram compiles a project-owned command through the Go build
// cache, then runs it with attached streams. When streams.In is a terminal the
// compiler and the program share the process group of the caller; otherwise they
// get their own, and signals are forwarded to it.
func RunProjectProgram(
	ctx context.Context,
	root string,
	packagePath string,
	args []string,
	streams Streams,
) error {
	streams = streams.withDefaults()
	temporary, err := os.CreateTemp("", programPattern(runtime.GOOS))
	if err != nil {
		return fmt.Errorf("godjango: create project executable: %w", err)
	}
	programPath := temporary.Name()
	if closeErr := temporary.Close(); closeErr != nil {
		_ = os.Remove(programPath)
		return fmt.Errorf("godjango: create project executable: %w", closeErr)
	}
	if removeErr := os.Remove(programPath); removeErr != nil {
		return fmt.Errorf("godjango: prepare project executable: %w", removeErr)
	}
	defer os.Remove(programPath)

	if packagePath == "" {
		return errors.New("godjango: project package path is required")
	}
	cleanPackage := filepath.Clean(packagePath)
	if filepath.IsAbs(cleanPackage) ||
		cleanPackage == ".." ||
		strings.HasPrefix(cleanPackage, ".."+string(filepath.Separator)) {
		return fmt.Errorf("godjango: project package %q must stay inside the project", packagePath)
	}
	packagePath = "." + string(filepath.Separator) + strings.TrimPrefix(
		cleanPackage,
		"."+string(filepath.Separator),
	)
	build := exec.Command("go", "build", "-buildvcs=false", "-o", programPath, packagePath)
	build.Dir = root
	build.Env = os.Environ()
	build.Stdout = streams.Out
	build.Stderr = streams.Err
	// The compiler reads nothing, but it belongs where the program will run.
	if err := runProgram(ctx, build, streams.In); err != nil {
		return attachedCommandError(ctx, err)
	}

	command := exec.Command(programPath, args...)
	command.Dir = root
	command.Env = os.Environ()
	command.Stdin = streams.In
	command.Stdout = streams.Out
	command.Stderr = streams.Err
	if err := runAttached(ctx, command); err != nil {
		return attachedCommandError(ctx, err)
	}
	return nil
}

// programPattern names the temporary program. Windows runs only a file whose name
// ends in .exe.
func programPattern(goos string) string {
	if goos == "windows" {
		return "godjango-manage-*.exe"
	}
	return "godjango-manage-*"
}

func attachedCommandError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if code, forwarded := forwardedExitCode(err); forwarded {
		return &ExitError{Code: code, Err: err}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Code: processExitCode(exitErr), Err: err}
	}
	return err
}

func commandStatus(ctx context.Context, err error, stderr io.Writer) int {
	if ctx.Err() != nil {
		return ExitCanceled
	}
	var commandErr *ExitError
	if errors.As(err, &commandErr) {
		return commandErr.Code
	}
	if code, forwarded := forwardedExitCode(err); forwarded {
		return code
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := processExitCode(exitErr)
		if code >= 0 {
			return code
		}
		return ExitCanceled
	}
	_, _ = fmt.Fprintln(stderr, err)
	return ExitFailure
}

func isHelp(argument string) bool {
	return argument == "--help" || argument == "-h" || argument == "help"
}

func (streams Streams) withDefaults() Streams {
	if streams.In == nil {
		streams.In = os.Stdin
	}
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.Err == nil {
		streams.Err = os.Stderr
	}
	return streams
}

const startProjectUsage = "usage: godjango startproject [--db postgres|sqlite] [--orgs] <name>"

const startProjectHelp = `Create a GoDjangGo project in a new directory

` + startProjectUsage + `

  --db postgres|sqlite  database the project uses (default postgres)
  --orgs                add organizations: a personal organization per user,
                        /o/{slug}/ pages, roles and invitations
`

const globalHelp = `GoDjangGo management utility

Usage:
  godjango startproject [--db postgres|sqlite] [--orgs] <name>
  godjango <project-command> [arguments]

Global commands:
  startproject       Create a GoDjangGo project
                     --db postgres|sqlite  database the project uses (default postgres)
                     --orgs                add organizations: a personal organization per
                                           user, /o/{slug}/ pages, roles and invitations
  version            Print the installed version

Project commands:
  startapp           Create and explicitly register an application
  runserver          Run the development server
  test               Run project unit tests
  check              Run project and application checks
  makemigration      Create an explicit SQL migration pair
  migrate            Apply pending migrations
  migrationstatus    Show migration status
  createsuperuser    Create an administrative user
  changepassword     Change a user's password
  dbshell            Open the configured database shell

Projects may explicitly register additional commands.
`
