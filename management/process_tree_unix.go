//go:build unix

package management

import (
	"os/exec"
	"syscall"
)

// endWithItsPrograms gives command a process group of its own, so that
// cancelling it tells every program it started to end as well. The function it
// returns kills what is left of the group once command has been waited for.
func endWithItsPrograms(command *exec.Cmd) (killRest func()) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		if err := syscall.Kill(-command.Process.Pid, syscall.SIGTERM); err != nil {
			return command.Process.Kill()
		}
		return nil
	}
	return func() {
		if command.Process != nil {
			_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		}
	}
}
