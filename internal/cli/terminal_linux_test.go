package cli

import (
	"os"
	"testing"
)

// openTerminal opens a terminal that nothing writes to, so a read of it
// blocks: the other end of a terminal is one itself.
func openTerminal(t *testing.T) *os.File {
	t.Helper()

	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}

	t.Cleanup(func() {
		if err := terminal.Close(); err != nil {
			t.Error(err)
		}
	})

	return terminal
}
