package cli

import (
	"io"
	"os"
	"testing"
	"time"
)

func TestTeeWithoutANameDoesNotWaitForATerminal(t *testing.T) {
	t.Parallel()

	// The other end of a terminal is one itself, and a read of it blocks.
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer terminal.Close()

	done := make(chan int, 1)

	go func() {
		done <- Main([]string{"tee"}, Env{
			Stdin: terminal, Stdout: io.Discard, Stderr: io.Discard,
			Lookup: func(string) (string, bool) { return "", false },
		})
	}()

	select {
	case code := <-done:
		if code != 2 {
			t.Errorf("exit code = %d, want 2", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tee is still reading the terminal")
	}
}
