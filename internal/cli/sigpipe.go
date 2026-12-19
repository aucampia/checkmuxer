package cli

import (
	"os"
	"os/signal"
	"syscall"
)

// catchSIGPIPE makes a write to a closed stdout or stderr fail with EPIPE,
// which the command can report, rather than kill checkmuxer part way, as
// before it completes a check run or between two changes on GitHub, until
// stop is called. A caught signal, unlike an
// ignored one, is reset to its default in the commands checkmuxer runs, so
// they still die of SIGPIPE.
func catchSIGPIPE() (stop func()) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGPIPE)

	return func() { signal.Stop(c) }
}
