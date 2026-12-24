package management

import (
	"context"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"
)

// repeatWindow is how long after the first signal another one counts as the same
// signal delivered twice: a terminal that hangs up signals every process of the
// job, and the parent forwards it as well.
const repeatWindow = time.Second

// interruptWatch cancels a command that runs in this process on the first
// signal, and ends the process on a later one.
type interruptWatch struct {
	cancel context.CancelFunc
	now    func() time.Time
	end    func(status int)

	// status and first belong to watch until finished is closed.
	status int
	first  time.Time

	signals  chan os.Signal
	done     chan struct{}
	finished chan struct{}
	stopping sync.Once
}

// watchInterrupts returns a context that SIGINT, SIGTERM, SIGHUP and the
// signals in more cancel. stop has to be called to hand the signals back.
func watchInterrupts(parent context.Context, input io.Reader, more ...os.Signal) (context.Context, *interruptWatch) {
	ctx, cancel := context.WithCancel(parent)
	watch := &interruptWatch{
		cancel:   cancel,
		now:      time.Now,
		signals:  make(chan os.Signal, 8),
		done:     make(chan struct{}),
		finished: make(chan struct{}),
	}
	restore := func() {}
	if terminal, ok := terminalInput(input); ok {
		fd := int(terminal.Fd())
		if modes, err := term.GetState(fd); err == nil {
			restore = func() {
				if terminalForeground(fd) {
					_ = term.Restore(fd, modes)
				}
			}
		}
	}
	watch.end = func(status int) {
		restore()
		os.Exit(status)
	}
	watched := []os.Signal{syscall.SIGTERM}
	// A signal the process was started to ignore, as under nohup, stays ignored.
	for _, optional := range append([]os.Signal{os.Interrupt, syscall.SIGHUP}, more...) {
		if !signal.Ignored(optional) {
			watched = append(watched, optional)
		}
	}
	signal.Notify(watch.signals, watched...)
	go watch.watch()
	return ctx, watch
}

func (watch *interruptWatch) watch() {
	defer close(watch.finished)
	for {
		select {
		case value := <-watch.signals:
			watch.receive(value)
		case <-watch.done:
			for {
				select {
				case value := <-watch.signals:
					watch.receive(value)
				default:
					return
				}
			}
		}
	}
}

func (watch *interruptWatch) receive(value os.Signal) {
	got, ok := value.(syscall.Signal)
	if !ok {
		got = syscall.SIGINT
	}
	if watch.status == 0 {
		watch.status = 128 + int(got)
		watch.first = watch.now()
		watch.cancel()
		return
	}
	if watch.now().Sub(watch.first) > repeatWindow {
		watch.end(128 + int(got))
	}
}

// stop removes the signal handling and returns 128 plus the number of the
// signal that cancelled the context, or 0.
func (watch *interruptWatch) stop() int {
	watch.stopping.Do(func() {
		signal.Stop(watch.signals)
		close(watch.done)
		<-watch.finished
		watch.cancel()
	})
	return watch.status
}
