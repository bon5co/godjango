//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package management

import "syscall"

const (
	getTermios = syscall.TIOCGETA
	setTermios = syscall.TIOCSETA
)
