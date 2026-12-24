//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package management

import (
	"os"
	"syscall"
	"unsafe"
)

// hideInput switches the echo of the terminal off before it returns, so that a
// prompt written afterwards never shows what is typed in answer to it. read
// returns one line, restore brings the terminal back.
func hideInput(terminal *os.File) (read func() (string, error), restore func(), err error) {
	var before syscall.Termios
	if err := terminalControl(terminal.Fd(), getTermios, unsafe.Pointer(&before)); err != nil {
		return nil, nil, err
	}
	hidden := before
	hidden.Lflag &^= syscall.ECHO
	hidden.Lflag |= syscall.ICANON | syscall.ISIG
	hidden.Iflag |= syscall.ICRNL
	if err := terminalControl(terminal.Fd(), setTermios, unsafe.Pointer(&hidden)); err != nil {
		return nil, nil, err
	}
	restore = func() {
		_ = terminalControl(terminal.Fd(), setTermios, unsafe.Pointer(&before))
	}
	return func() (string, error) { return readLine(terminal) }, restore, nil
}

// terminalForeground reports whether this process may change the terminal: a
// job in the background is stopped when it tries.
func terminalForeground(fd int) bool {
	var group int32
	err := terminalControl(uintptr(fd), syscall.TIOCGPGRP, unsafe.Pointer(&group))
	return err == nil && int(group) == syscall.Getpgrp()
}

func terminalControl(fd, request uintptr, argument unsafe.Pointer) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(argument)); errno != 0 {
		return errno
	}
	return nil
}
