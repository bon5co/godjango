package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/bon5co/godjango/migrations"
	gdproject "github.com/bon5co/godjango/project"
	"github.com/spf13/cobra"
)

type Command struct {
	Name    string
	Summary string
	Run     func(context.Context, []string, Streams) error
}

type ProjectOptions struct {
	Project             *gdproject.Project
	WorkingDirectory    string
	Scaffolder          Scaffolder
	MigrationScaffolder migrations.Scaffolder
	Services            ProjectServices
	Commands            []Command
}

// ExecuteProject runs the command registry compiled into cmd/manage.
//
// SIGINT, SIGTERM and SIGHUP cancel the context of a command that runs in this
// process, and a later one ends the process. The commands that run a program,
// runserver, test and dbshell, leave those signals to it. The signal handling is
// gone when ExecuteProject returns.
func ExecuteProject(ctx context.Context, args []string, options ProjectOptions, streams Streams) int {
	streams = streams.withDefaults()
	workingDirectory := options.WorkingDirectory
	if workingDirectory == "" {
		var err error
		workingDirectory, err = os.Getwd()
		if err != nil {
			_, _ = fmt.Fprintln(streams.Err, err)
			return ExitFailure
		}
	}

	// The context of the caller; the one of the command is cancelled by signals
	// as well.
	caller := ctx
	var watch *interruptWatch
	var programs *attachment
	if len(args) > 0 && runsProgram(args[0]) {
		ctx, programs = withAttachment(ctx, args[0])
	} else {
		ctx, watch = watchInterrupts(ctx, streams.In)
		defer watch.stop()
	}

	// Cobra runs this once the command line has been accepted.
	accepted := false
	// custom is set when a command the project added runs.
	custom := false
	root := &cobra.Command{
		Use:           "manage",
		Short:         "GoDjangGo project management",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			accepted = true
			return nil
		},
	}
	root.SetArgs(args)
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)

	testCommand := &cobra.Command{
		Use:                "test [packages] [-- go-test-arguments]",
		Short:              "Run project unit tests",
		DisableFlagParsing: true,
		RunE: func(_ *cobra.Command, commandArgs []string) error {
			return RunUnitTests(ctx, workingDirectory, commandArgs, streams)
		},
	}
	root.AddCommand(testCommand)

	checkCommand := &cobra.Command{
		Use:   "check",
		Short: "Run project and application checks",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if options.Project == nil {
				return runtimeFailure(errors.New("godjango check: project configuration is unavailable"))
			}
			if err := options.Project.Check(ctx); err != nil {
				return runtimeFailure(err)
			}
			_, _ = fmt.Fprintln(streams.Out, "System check identified no issues.")
			return nil
		},
	}
	root.AddCommand(checkCommand)

	startAppCommand := &cobra.Command{
		Use:   "startapp <name>",
		Short: "Create and explicitly register an application",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, commandArgs []string) error {
			projectRoot, err := DiscoverProject(workingDirectory)
			if err != nil {
				return err
			}
			// The project knows what it registers, the registry files may not
			// show it.
			if options.Project != nil {
				if _, registered := options.Project.App(commandArgs[0]); registered {
					return refusedName("godjango startapp: the project already registers an app named %q", commandArgs[0])
				}
			}
			if err := options.Scaffolder.StartApp(projectRoot, commandArgs[0]); err != nil {
				if !scaffoldIdentifier.MatchString(commandArgs[0]) {
					return usageError{err}
				}
				return err
			}
			_, _ = fmt.Fprintf(streams.Out, "Created app %s\n", commandArgs[0])
			return nil
		},
	}
	root.AddCommand(startAppCommand)

	addProjectServiceCommands(root, ctx, workingDirectory, options, streams)

	reserved := map[string]struct{}{
		"changepassword":  {},
		"check":           {},
		"createsuperuser": {},
		"dbshell":         {},
		"help":            {},
		"makemigration":   {},
		"migrate":         {},
		"migrationstatus": {},
		"runserver":       {},
		"startapp":        {},
		"test":            {},
	}
	for _, registered := range options.Commands {
		if registered.Name == "" || registered.Run == nil {
			_, _ = fmt.Fprintln(streams.Err, "godjango: custom commands require a name and runner")
			return ExitUsage
		}
		if _, conflict := reserved[registered.Name]; conflict {
			_, _ = fmt.Fprintf(streams.Err, "godjango: command %q is already registered\n", registered.Name)
			return ExitUsage
		}
		reserved[registered.Name] = struct{}{}
		command := registered
		root.AddCommand(&cobra.Command{
			Use:                command.Name,
			Short:              command.Summary,
			DisableFlagParsing: true,
			RunE: func(_ *cobra.Command, commandArgs []string) error {
				custom = true
				return command.Run(ctx, commandArgs, streams)
			},
		})
	}

	err := root.ExecuteContext(ctx)
	cancelled := !custom && errors.Is(caller.Err(), context.Canceled)
	if watch != nil {
		return commandExitStatus(err, watch.stop(), cancelled, accepted, streams.Err)
	}
	// A signal that ended the program ends the command, and there is nothing to
	// add to what the program printed.
	if status := int(programs.status.Load()); status != 0 {
		return status
	}
	return commandExitStatus(err, 0, cancelled, accepted, streams.Err)
}

// runsProgram reports whether a command hands the terminal and the signals to
// another program.
func runsProgram(command string) bool {
	return command == "runserver" || command == "test" || command == "dbshell"
}

// usageError marks a command that was called wrongly.
type usageError struct{ error }

func (usage usageError) Unwrap() error { return usage.error }

// builtinFailure marks the failure of a built-in command. Unlike an *ExitError a
// command chose itself, an interrupt replaces its status.
type builtinFailure struct{ error }

func (failure builtinFailure) Unwrap() error { return failure.error }

// commandExitStatus prints what a command returned and gives its exit status.
// interrupted is the status of the signal that cancelled the command, or 0,
// cancelled says that the command is a built-in one whose context the caller
// had cancelled, and accepted says that the command line was valid.
func commandExitStatus(err error, interrupted int, cancelled, accepted bool, stderr io.Writer) int {
	var forwarded *forwardedSignalError
	if errors.As(err, &forwarded) {
		return forwarded.code
	}
	var exitErr *ExitError
	var builtin builtinFailure
	failed := errors.As(err, &builtin)
	chosen := errors.As(err, &exitErr) && !failed
	var usage usageError
	misused := !accepted || errors.As(err, &usage) || errors.Is(err, ErrProjectNotFound)
	// A built-in command that failed because it was cancelled was cancelled,
	// however its failure words that.
	if interrupted == 0 && err != nil && !chosen && !misused &&
		(cancelled || failed && errors.Is(err, context.Canceled)) {
		interrupted = ExitCanceled
	}
	if interrupted != 0 && !chosen {
		// The status a failure carries is not the one the command ends with.
		if failed {
			err = builtin.error
		}
		// Being cancelled is no news to whoever cancelled.
		if err != nil && !errors.Is(err, context.Canceled) {
			_, _ = fmt.Fprintln(stderr, err)
		}
		return interrupted
	}
	if err == nil {
		return ExitOK
	}
	_, _ = fmt.Fprintln(stderr, err)
	switch {
	case exitErr != nil:
		return exitErr.Code
	case errors.Is(err, context.Canceled):
		return ExitCanceled
	case misused:
		return ExitUsage
	default:
		return ExitFailure
	}
}
