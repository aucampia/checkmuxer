package cli

import (
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/aucampia/checkmuxer/internal/signals"
)

// outlast catches the signals that would leave the work of the command args
// name half done, until release is called. It comes before the arguments are
// parsed, which takes long enough for one to land.
func outlast(args []string) (release func()) {
	var sigs []os.Signal

	// --color, the one flag that can come first, takes a value.
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if args[0] == "--color" {
			args = args[1:]
		}

		args = args[min(1, len(args)):]
	}

	if len(args) > 0 {
		switch args[0] {
		// A runner can send SIGTERM again while a script's trap runs end, as
		// mise does each time another task fails, which would leave the check
		// open.
		case "end":
			sigs = []os.Signal{syscall.SIGTERM}
		// A signal for the command piped in reaches tee too, which has what
		// the command prints as it stops still to copy. Its input's end ends
		// it.
		case "tee":
			sigs = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT}
		}
	}

	caught := make(chan os.Signal, 1)
	signals.Notify(caught, sigs...)

	return func() { signal.Stop(caught) }
}
