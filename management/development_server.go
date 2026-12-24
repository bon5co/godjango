package management

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

const developmentPort = 8000

const runServerUsage = `Run the development server

Usage:
  godjango runserver [address]

Without an address the server listens on 127.0.0.1, at PORT or at 8000.
`

// runServerFlags looks for a flag among the arguments of runserver, which takes
// none. --help and -h write the usage to out, and every other argument that
// starts with "-" is an error. done says that no server is to be started.
func runServerFlags(args []string, out io.Writer) (done bool, err error) {
	for _, argument := range args {
		switch {
		case argument == "--help" || argument == "-h":
			_, _ = io.WriteString(out, runServerUsage)
			return true, nil
		case strings.HasPrefix(argument, "-"):
			return true, fmt.Errorf(
				"godjango runserver: unknown flag %q; usage: godjango runserver [address]", argument)
		}
	}
	return false, nil
}

// RunDevelopmentServer runs ./cmd/server of the project around the working
// directory. args holds at most one address to listen on. Without one the server
// listens on 127.0.0.1, at port, which is the PORT setting, or at 8000 when port
// is 0. An argument that starts with "-" starts nothing: --help and -h print the
// usage, the others are wrong usage.
func RunDevelopmentServer(ctx context.Context, port int, args []string, streams Streams) error {
	if done, err := runServerFlags(args, streams.withDefaults().Out); done {
		if err != nil {
			return &ExitError{Code: ExitUsage, Err: err}
		}
		return nil
	}
	if len(args) > 1 {
		return &ExitError{Code: ExitUsage, Err: fmt.Errorf(
			"godjango runserver: give at most one address, not %d arguments", len(args))}
	}
	root, err := DiscoverProject(".")
	if err != nil {
		return err
	}
	if len(args) == 0 {
		if port == 0 {
			port = developmentPort
		}
		if port < 1 || port > 65535 {
			return fmt.Errorf("godjango runserver: PORT must be between 1 and 65535, not %d", port)
		}
		args = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	}
	return RunProjectProgram(ctx, root, "./cmd/server", args, streams)
}
