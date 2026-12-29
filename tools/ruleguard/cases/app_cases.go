//go:build rulecases

package cases

import (
	"github.com/aucampia/checkmuxer/internal/ghapp"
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
	signals.Notify(c, interrupts...)
	signal.Notify(c, interrupts...) // want `catch interrupts\(\) with internal/signals' Notify`
}

// The keyring rule's cases.
func appKeyring(account string, kr ghapp.Keyring) {
	_, _ = ghapp.Keyring{}.Get(account)      // want `call the keyring through appSession\.keyring`
	_ = (ghapp.Keyring{}).CheckSlot(account) // want `call the keyring through appSession\.keyring`
	_ = kr.Delete(account)

	local := ghapp.Keyring{} // want `call the keyring through appSession\.keyring`
	_ = local.Delete(account)

	var declared ghapp.Keyring // want `call the keyring through appSession\.keyring`
	_ = declared.Delete(account)

	_ = new(ghapp.Keyring).Delete(account) // want `call the keyring through appSession\.keyring`
}
