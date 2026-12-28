// Package signals catches signals without undoing what a caller ignores.
package signals

import (
	"os"
	"os/signal"
)

// Notify relays sigs to c as signal.Notify does, but leaves out each one that
// is ignored, as SIGHUP is under nohup and SIGINT in a script's background
// job: catching it would undo that, and reset it to the default in every
// command started afterwards. With all of them left out, it relays none.
func Notify(c chan<- os.Signal, sigs ...os.Signal) {
	// One at a time, as signal.Notify with no signals relays every signal.
	for _, sig := range sigs {
		if !signal.Ignored(sig) {
			signal.Notify(c, sig)
		}
	}
}
