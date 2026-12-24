//go:build !(linux || darwin || dragonfly || freebsd || netbsd || openbsd)

package management

import (
	"os"

	"golang.org/x/term"
)

// hideInput reads a line that the terminal does not show. restore brings the
// terminal back when the read is abandoned.
func hideInput(terminal *os.File) (read func() (string, error), restore func(), err error) {
	fd := int(terminal.Fd())
	before, err := term.GetState(fd)
	if err != nil {
		return nil, nil, err
	}
	read = func() (string, error) {
		line, err := term.ReadPassword(fd)
		return string(line), err
	}
	return read, func() { _ = term.Restore(fd, before) }, nil
}

func terminalForeground(int) bool {
	return true
}
