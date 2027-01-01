package spec

import (
	"io"
	"os"
	"testing"
)

// Terminal is the far end of a pseudo-terminal, where its user sits.
type Terminal struct{ master *os.File }

// StartOnTerminal starts argv as Start does, with a new terminal as its stdin
// and as the controlling terminal of its session, in whose foreground it is.
func StartOnTerminal(t *testing.T, opts Options, argv ...string) (*Process, Terminal) {
	t.Helper()

	master, terminal := openPTY(t)

	// Read what the terminal shows, such as the echo of a Ctrl-C: macOS holds
	// up the exit of a process while that waits to be read.
	go func() {
		_, _ = io.Copy(io.Discard, master) //nolint:errcheck // Ends when the terminal is closed.
	}()

	t.Cleanup(func() {
		for _, f := range []*os.File{terminal, master} {
			if err := f.Close(); err != nil {
				t.Error(err)
			}
		}
	})

	return start(t, opts, terminal, argv), Terminal{master: master}
}

// CtrlC types Ctrl-C, on which the terminal sends SIGINT to its foreground
// process group.
func (term Terminal) CtrlC(t *testing.T) {
	t.Helper()

	if _, err := term.master.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
}
