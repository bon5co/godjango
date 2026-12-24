//go:build unix

package management

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests in this file drive a terminal with expect(1). "run" starts a command
// the way a script would, "shell" starts an interactive shell with job control.
// Each prints the exit status and the modes the terminal was left in.
const cliExpectProcs = `
set timeout 180
proc killtree {pid} {
    if {![catch {exec pgrep -P $pid} children]} { foreach c $children { killtree $c } }
    catch { exec kill -9 $pid }
}
proc fail {why} {
    puts "\n--- $why ---"
    catch { puts [exec ps -e -o pid=,ppid=,pgid=,tpgid=,stat=,args=] }
    catch { killtree [exp_pid] }
    exit 1
}
proc want {text} {
    expect {
        -ex $text {}
        timeout { fail "no $text" }
        eof { fail "ended before $text" }
    }
}
proc run {args} {
    global spawn_id
    spawn -noecho sh -c {trap : INT QUIT; "$@"; echo status=$?; echo modes: $(stty -a); echo END-OF-RUN} sh {*}$args
}
proc finished {status} {
    want "status=$status\r"
    want "END-OF-RUN"
    expect {
        eof {}
        timeout { fail "still running" }
    }
    wait
}
`

func cliExpect(t *testing.T, directory string, environment []string, script string) string {
	t.Helper()
	expect, err := exec.LookPath("expect")
	if err != nil {
		t.Skip("expect(1) is not installed")
	}
	path := filepath.Join(t.TempDir(), "drive.exp")
	if err := os.WriteFile(path, []byte(cliExpectProcs+script), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cliPatience)
	defer cancel()
	command := exec.CommandContext(ctx, expect, "-f", path)
	command.Dir, command.Env, command.WaitDelay = directory, environment, 5*time.Second
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("terminal session failed: %v\n%s", err, output)
	}
	return string(output)
}

var cliModes = regexp.MustCompile(`modes: [^\r\n]*`)

// cliWantEcho checks that every command left the terminal echoing.
func cliWantEcho(t *testing.T, output string, commands int) {
	t.Helper()
	left := cliModes.FindAllString(output, -1)
	if len(left) != commands {
		t.Fatalf("modes were printed %d times, want %d:\n%s", len(left), commands, output)
	}
	for _, modes := range left {
		fields := strings.Fields(modes)
		if !slices.Contains(fields, "echo") || slices.Contains(fields, "-echo") {
			t.Fatalf("the terminal was left without echo: %s\n%s", modes, output)
		}
	}
}

// cliTerminalProject is a generated project with an installed command beside it.
// Every program the command starts has mark in its path.
type cliTerminalProject struct {
	root, cli, mark string
	environment     []string
}

func newCLITerminalProject(t *testing.T, databaseName string) cliTerminalProject {
	t.Helper()
	if _, err := exec.LookPath("expect"); err != nil {
		t.Skip("expect(1) is not installed")
	}
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	scaffolder := Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: frameworkRoot, Database: databaseName}
	root, err := scaffolder.StartProject(context.Background(), t.TempDir(), "bookshelf")
	if err != nil {
		t.Fatalf("StartProject: %v", err)
	}
	directory, err := os.MkdirTemp("", "cliterm-*")
	if err != nil {
		t.Fatal(err)
	}
	mark := filepath.Base(directory)
	t.Cleanup(func() {
		// Whatever happened, nothing of this project is left running.
		_ = exec.Command("pkill", "-9", "-f", mark).Run()
		_ = os.RemoveAll(directory)
	})
	cli := filepath.Join(directory, "godjango")
	runGo(t, frameworkRoot, "build", "-o", cli, "./cmd/godjango")
	temporary := filepath.Join(directory, "tmp")
	if err := os.Mkdir(temporary, 0o700); err != nil {
		t.Fatal(err)
	}
	return cliTerminalProject{
		root: root,
		cli:  cli,
		mark: mark,
		environment: append(os.Environ(),
			"SESSION_SECRET=0123456789012345678901234567890123456789",
			"CLI="+cli,
			"TMPDIR="+temporary,
			// The brackets keep a search for the mark from finding itself.
			"MARK=["+mark[:1]+"]"+mark[1:],
			"TERM=dumb",
		),
	}
}

func TestCLITerminalPrompts(t *testing.T) {
	project := newCLITerminalProject(t, "sqlite")
	ctx, cancel := context.WithTimeout(context.Background(), cliPatience)
	defer cancel()
	migrate := exec.CommandContext(ctx, project.cli, "migrate")
	migrate.Dir, migrate.Env, migrate.WaitDelay = project.root, project.environment, 5*time.Second
	if output, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("migrate: %v\n%s", err, output)
	}
	const password = "correct-horse-battery-9X"
	noPassword := func(t *testing.T, output string) {
		t.Helper()
		if strings.Contains(output, password) {
			t.Fatalf("the password was shown:\n%s", output)
		}
	}

	t.Run("interrupt at every prompt", func(t *testing.T) {
		output := cliExpect(t, project.root, project.environment, `
run $env(CLI) createsuperuser
want "Username: "
send "\003"
finished 130

run $env(CLI) createsuperuser
want "Username: "
send "root\r"
want "Email address: "
send "\003"
finished 130

run $env(CLI) createsuperuser --username root --email root@example.com
want "Password: "
send "correct-horse-battery-9X"
send "\003"
finished 130

run $env(CLI) createsuperuser --username root --email root@example.com
want "Password: "
send "correct-horse-battery-9X\r"
want "Password (again): "
send "\003"
finished 130
`)
		cliWantEcho(t, output, 4)
		noPassword(t, output)
	})

	t.Run("createsuperuser and changepassword", func(t *testing.T) {
		output := cliExpect(t, project.root, project.environment, `
run $env(CLI) createsuperuser
want "Username: "
send "root\r"
want "Email address: "
send "root@example.com\r"
want "Password: "
send "correct-horse-battery-9X\r"
want "Password (again): "
send "correct-horse-battery-9X\r"
want "Superuser root created."
finished 0

run $env(CLI) changepassword root
want "Password: "
send "correct-horse-battery-9X\r"
want "Password (again): "
send "correct-horse-battery-9X\r"
want "Password changed for root."
finished 0

run $env(CLI) changepassword root
want "Password: "
send "\003"
finished 130
`)
		cliWantEcho(t, output, 3)
		noPassword(t, output)
	})

	t.Run("quit at the password prompt", func(t *testing.T) {
		output := cliExpect(t, project.root, project.environment, `
run $env(CLI) changepassword root
want "Password: "
send "\034"
finished 131
`)
		cliWantEcho(t, output, 1)
		if strings.Contains(output, "goroutine ") {
			t.Fatalf("Ctrl-\\ at a prompt printed a dump:\n%s", output)
		}
	})

	t.Run("dbshell", func(t *testing.T) {
		if _, err := exec.LookPath("sqlite3"); err != nil {
			t.Skip("sqlite3 is not installed")
		}
		output := cliExpect(t, project.root, project.environment, `
run $env(CLI) dbshell
want "sqlite> "
send "select 6*7;\r"
want "42"
# At its prompt the shell lives through Ctrl-C. During a statement it would
# count the interruption as an error of its own.
want "sqlite> "
send "\003"
send "\r"
send "select 'st' || 'ill here';\r"
want "still here"
send ".exit 3\r"
finished 3
`)
		cliWantEcho(t, output, 1)
	})
}

// cliFreeAddress is a port nothing listens on.
func cliFreeAddress(t *testing.T) (string, int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return listener.Addr().String(), port
}

// cliServerSession starts runserver as a job of an interactive shell and waits
// until it answers. godjango, the project's manage program and its server are
// the three processes of that job.
const cliServerSession = `
proc processes {} {
    if {[catch {exec sh -c "ps -e -o stat=,args= | grep '$::env(MARK)'"} listing]} { return {} }
    return [split $listing "\n"]
}
proc healthz {} {
    set channel [socket 127.0.0.1 $::env(PORT)]
    fconfigure $channel -translation crlf -buffering full
    puts $channel "GET /healthz HTTP/1.0\nHost: 127.0.0.1\n"
    flush $channel
    set reply [gets $channel]
    close $channel
    if {![string match "*204*" $reply]} { fail "healthz answered $reply" }
}
proc gone {status} {
    want "CLI> "
    send "report\r"
    want "status=$status\r"
    want "END-OF-RUN"
    want "CLI> "
    if {[llength [processes]] != 0} { fail "processes left: [processes]" }
    if {![catch {socket 127.0.0.1 $::env(PORT)} channel]} { fail "the port is still in use" }
}
spawn -noecho bash --noprofile --rcfile $env(RC) -i
want "CLI> "
send "\"\$CLI\" runserver 127.0.0.1:$env(PORT)\r"
expect {
    -re {(Starting development server at|Listening on) [^\n]*\n} {}
    timeout { fail "no server" }
    eof { fail "the shell ended" }
}
healthz
if {[llength [processes]] != 3} { fail "want three processes: [processes]" }
`

func TestCLITerminalServerJob(t *testing.T) {
	project := newCLITerminalProject(t, "sqlite")
	rc := filepath.Join(t.TempDir(), "rc")
	if err := os.WriteFile(rc, []byte(`PS1='CLI> '
bind 'set enable-bracketed-paste off'
report() { local status=$?; echo status=$status; echo modes: $(stty -a); echo END-OF-RUN; }
`), 0o600); err != nil {
		t.Fatal(err)
	}
	drive := func(t *testing.T, script string) {
		t.Helper()
		address, port := cliFreeAddress(t)
		environment := append(slices.Clone(project.environment), "RC="+rc, "PORT="+strconv.Itoa(port))
		output := cliExpect(t, project.root, environment, cliServerSession+script)
		cliWantEcho(t, output, 1)
		listener, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatalf("the port is not free: %v\n%s", err, output)
		}
		_ = listener.Close()
	}

	t.Run("Ctrl-C ends every process", func(t *testing.T) {
		drive(t, `
send "\003"
gone 130
`)
	})

	t.Run("Ctrl-Z stops the job and fg continues it", func(t *testing.T) {
		drive(t, `
send "\032"
want "Stopped"
want "CLI> "
set tries 0
while {1} {
    set running {}
    foreach line [processes] {
        if {[string index [string trim $line] 0] ne "T"} { lappend running $line }
    }
    if {[llength [processes]] == 3 && [llength $running] == 0} break
    if {[incr tries] > 1200} { fail "not all stopped: [processes]" }
    after 100
}
send "fg\r"
healthz
if {[llength [processes]] != 3} { fail "want three processes: [processes]" }
send "\003"
gone 130
`)
	})

	t.Run("Ctrl-backslash ends every process", func(t *testing.T) {
		drive(t, `
send "\034"
gone 131
`)
	})

	// SIGTERM and SIGHUP for the command line alone are passed along the chain.
	for name, status := range map[string]string{"TERM": "143", "HUP": "129"} {
		t.Run("SIG"+name+" to godjango alone", func(t *testing.T) {
			drive(t, `
exec kill -`+name+` [exec pgrep -f "^$env(CLI) runserver"]
gone `+status+`
`)
		})
	}
}

// cliAskForPassword listens like a PostgreSQL server that wants a password.
func cliAskForPassword(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer connection.Close()
				for {
					var length uint32
					if binary.Read(connection, binary.BigEndian, &length) != nil || length < 8 || length > 1<<16 {
						return
					}
					message := make([]byte, length-4)
					if _, err := io.ReadFull(connection, message); err != nil {
						return
					}
					// Requests for TLS and GSSAPI are refused, the startup
					// message is answered with a request for a password.
					switch binary.BigEndian.Uint32(message) {
					case 80877103, 80877104:
						_, _ = connection.Write([]byte{'N'})
						continue
					}
					_, _ = connection.Write([]byte{'R', 0, 0, 0, 8, 0, 0, 0, 3})
					_, _ = io.Copy(io.Discard, connection)
					return
				}
			}()
		}
	}()
	return listener.Addr().String()
}

func TestCLITerminalDatabaseShellPasswordPrompt(t *testing.T) {
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("psql is not installed")
	}
	project := newCLITerminalProject(t, "postgres")
	environment := append(slices.Clone(project.environment),
		"DATABASE_URL=postgres://reader@"+cliAskForPassword(t)+"/shelf?sslmode=disable",
		"PGPASSFILE=/dev/null", "PGPASSWORD=",
	)
	output := cliExpect(t, project.root, environment, `
unset env(PGPASSWORD)
run $env(CLI) dbshell
want "Password for user reader: "
send "correct-horse-battery-9X"
send "\003"
finished 130
`)
	cliWantEcho(t, output, 1)
	if strings.Contains(output, "correct-horse") {
		t.Fatalf("the password was shown:\n%s", output)
	}
}

// A command that does not react to being cancelled is ended by a later Ctrl-C,
// and the terminal echoes again although the command had switched that off.
func TestCLITerminalSecondInterruptRestoresTheEcho(t *testing.T) {
	environment := append(os.Environ(),
		"SELF="+os.Args[0],
		"CLI_HELPER=project",
		"CLI_HELPER_ROOT="+t.TempDir(),
		"CLI_HELPER_ARGS=deaf-without-echo",
	)
	output := cliExpect(t, t.TempDir(), environment, `
run $env(SELF) {-test.run=^TestCLIHelperProcess$}
want "echo off"
send "\003"
want "cancelled"
# The rule is about time: more than a second has to pass since the first.
after 1200
send "\003"
finished 130
`)
	cliWantEcho(t, output, 1)
}
