//go:build !unix

package management

import (
	"os/exec"
	"strconv"
)

// endWithItsPrograms makes cancelling command end the programs it started as
// well. taskkill ends a tree of processes on Windows; where there is none only
// command itself is killed. What is left once command has been waited for cannot
// be found from here, so the function it returns does nothing.
func endWithItsPrograms(command *exec.Cmd) (killRest func()) {
	command.Cancel = func() error {
		tree := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(command.Process.Pid))
		if err := tree.Run(); err != nil {
			return command.Process.Kill()
		}
		return nil
	}
	return func() {}
}
