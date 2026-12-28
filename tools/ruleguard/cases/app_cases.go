//go:build rulecases

package cases

import (
	"github.com/aucampia/checkmuxer/internal/signals"
	"os"
	"os/signal"
	"syscall"
)

// The hangup rule's cases for a github app command's file.
func appHangup(c chan os.Signal, interrupts []os.Signal) {
	signal.Notify(c, os.Interrupt, syscall.SIGHUP)  // want `a github app command catches interrupts`
	signal.Notify(c, syscall.SIGHUP)                // want `a github app command catches interrupts`
	signals.Notify(c, os.Interrupt, syscall.SIGHUP) // want `a github app command catches interrupts`
	signal.Notify(c, syscall.SIGTERM)
	signal.Notify(c, interrupts...)
}
