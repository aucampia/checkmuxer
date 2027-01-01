package signals

import (
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// dieWait is how long a signal sent to this process has to end it.
const dieWait = time.Second

// Die ends the process by sig, so its parent sees what it saw of a command
// that sig killed. It returns when it can't, such as where sig is ignored.
func Die(sig syscall.Signal) {
	if signal.Ignored(sig) {
		return
	}

	if sig == syscall.SIGHUP || sig == syscall.SIGINT || sig == syscall.SIGTERM || sig == syscall.SIGKILL {
		signal.Reset(sig)

		if syscall.Kill(os.Getpid(), sig) == nil {
			time.Sleep(dieWait) //nolint:gocritic // The signal ends the wait.
		}

		return
	}

	// Go's runtime keeps a handler of its own for the others, which doesn't
	// end the process, or ends it otherwise, so a shell dies in its place.
	// bash as /bin/sh ignores SIGQUIT, and exits instead.
	script := `ulimit -c 0; kill -"$0" "$$"; exit $((128 + $0))`

	if err := syscall.Exec("/bin/sh", []string{"sh", "-c", script, strconv.Itoa(int(sig))}, []string{}); err != nil {
		// The caller exits with the code a shell would give.
		return
	}
}
