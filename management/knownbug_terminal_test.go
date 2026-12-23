//go:build unix

package management

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bon5co/godjango/internal/knownbug"
)

// README.md "Quickstart" types these commands into a terminal. A real pty is the
// only way to see what happens: expect gives the godjango process a controlling
// terminal and makes it the foreground job, exactly as a shell does.
func TestIssue47InteractiveCommandsReadTheTerminal(t *testing.T) {
	knownbug.Expect(t, 47, "no second prompt after 20s")
	expect, err := exec.LookPath("expect")
	if err != nil {
		t.Skip("expect(1) is not installed")
	}
	frameworkRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	scaffolder := Scaffolder{FrameworkVersion: "v0.0.0", FrameworkReplace: frameworkRoot, Database: "sqlite"}
	root, err := scaffolder.StartProject(context.Background(), parent, "bookshelf")
	if err != nil {
		t.Fatalf("StartProject: %v", err)
	}
	cli := filepath.Join(parent, "godjango")
	runGo(t, frameworkRoot, "build", "-o", cli, "./cmd/godjango")
	environment := append(os.Environ(), "SESSION_SECRET=0123456789012345678901234567890123456789", "CLI="+cli)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	migrate := exec.CommandContext(ctx, cli, "migrate")
	migrate.Dir, migrate.Env, migrate.WaitDelay = root, environment, 5*time.Second
	if output, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("migrate: %v\n%s", err, output)
	}

	drive := func(t *testing.T, script string) {
		t.Helper()
		// Whatever happens, the whole process tree is killed, so the bug
		// cannot hold the test open. On a timeout the states are printed and
		// Ctrl-C is tried first.
		prelude := `
proc killtree {pid} {
    if {![catch {exec pgrep -P $pid} children]} { foreach c $children { killtree $c } }
    catch { exec kill -9 $pid }
}
proc states {pid} {
    catch { puts [exec ps -o pid=,ppid=,pgid=,tpgid=,stat=,command= -p $pid] }
    if {![catch {exec pgrep -P $pid} children]} { foreach c $children { states $c } }
}
proc fail {why} {
    set p [exp_pid]
    puts "\n--- $why ---"
    puts "  PID  PPID  PGID TPGID STAT COMMAND"
    states $p
    send "\003"
    after 3000
    if {![catch {exec kill -0 $p}]} { puts "--- godjango still running 3s after Ctrl-C ---" }
    killtree $p
    exit 1
}
`
		path := filepath.Join(t.TempDir(), "drive.exp")
		if err := os.WriteFile(path, []byte(prelude+script), 0o600); err != nil {
			t.Fatal(err)
		}
		limit, stop := context.WithTimeout(context.Background(), 4*time.Minute)
		defer stop()
		command := exec.CommandContext(limit, expect, "-f", path)
		command.Dir, command.Env, command.WaitDelay = root, environment, 5*time.Second
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("terminal session failed: %v\n%s", err, output)
		}
	}

	t.Run("createsuperuser", func(t *testing.T) {
		drive(t, `
set timeout 120
spawn $env(CLI) createsuperuser --username root --email root@example.com
expect {
    -ex "Password: " {}
    timeout { fail "no password prompt" }
}
set timeout 20
after 2000
send "correct-horse-battery-9X\r"
expect {
    -ex "Password (again): " {}
    timeout { fail "typed the password and pressed Enter; no second prompt after 20s" }
}
send "correct-horse-battery-9X\r"
expect {
    -ex "Superuser root created." {}
    timeout { fail "user not created" }
}
expect eof
`)
	})
}
