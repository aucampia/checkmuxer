package cli

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

type written chan string

func (w written) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}

// The window is set here, so that no real clock decides what counts as a
// press of its own, which a spec test couldn't do.
func TestHoldInterruptsTellsARepeatFromTheSamePress(t *testing.T) {
	// Keeps an interrupt that comes late from killing the tests.
	late := make(chan os.Signal, 8)
	signal.Notify(late, os.Interrupt)
	t.Cleanup(func() { signal.Stop(late) })

	for name, tt := range map[string]struct {
		window time.Duration
		aborts bool
	}{
		"within the window": {time.Hour, false},
		"after it":          {0, true},
	} {
		t.Run(name, func(t *testing.T) {
			stderr := make(written, 8)
			s := &appSession{env: &Env{Stderr: stderr}}
			aborted := make(chan struct{})
			done := s.holdInterruptsFor(tt.window, func() { close(aborted) })

			defer done()

			interrupt(t)

			select {
			case <-stderr:
			case <-time.After(10 * time.Second):
				t.Fatal("no warning on the first interrupt")
			}

			interrupt(t)

			// Long enough to see an abort that shouldn't happen; one that
			// should is waited for.
			wait := 100 * time.Millisecond
			if tt.aborts {
				wait = 10 * time.Second
			}

			select {
			case <-aborted:
				if !tt.aborts {
					t.Error("aborted on the same press")
				}
			case <-time.After(wait):
				if tt.aborts {
					t.Error("didn't abort on a second press")
				}
			}
		})
	}
}

// A hangup counts for neither of the two interrupts that abort: it takes one
// to be the first and another to abort.
func TestHoldInterruptsDoesNotCountAHangup(t *testing.T) {
	// Keeps a signal that comes late from killing the tests.
	late := make(chan os.Signal, 8)
	signal.Notify(late, os.Interrupt, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(late) })

	stderr := make(written, 8)
	s := &appSession{env: &Env{Stderr: stderr}}
	aborted := make(chan struct{})
	done := s.holdInterruptsFor(0, func() { close(aborted) })

	defer done()

	send(t, syscall.SIGHUP)

	select {
	case got := <-stderr:
		if !strings.Contains(got, "Interrupt twice to abort") {
			t.Errorf("the warning on a hangup = %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no warning on the hangup")
	}

	// A second hangup counts no more than the first. It is given time to be
	// taken first, since two signals can arrive out of order.
	send(t, syscall.SIGHUP)

	select {
	case <-aborted:
		t.Fatal("aborted on a second hangup")
	case <-time.After(100 * time.Millisecond):
	}

	send(t, syscall.SIGINT)

	select {
	case <-aborted:
		t.Fatal("aborted on the first interrupt after a hangup")
	case <-time.After(100 * time.Millisecond):
	}

	send(t, syscall.SIGINT)

	select {
	case <-aborted:
	case <-time.After(10 * time.Second):
		t.Error("didn't abort on a second interrupt")
	}
}

func interrupt(t *testing.T) {
	t.Helper()

	send(t, syscall.SIGINT)
}

func send(t *testing.T, sig syscall.Signal) {
	t.Helper()

	if err := syscall.Kill(os.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
}
