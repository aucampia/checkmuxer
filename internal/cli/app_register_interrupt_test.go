package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/github"
)

// onWrite keeps what is written, and calls fn at each write.
type onWrite struct {
	mu  sync.Mutex
	got strings.Builder
	fn  func()
}

func (w *onWrite) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.fn()

	return w.got.Write(p)
}

// interruptedLater is a context that says it is done from the second time its
// Err is asked, as when an interrupt comes after register's first check.
type interruptedLater struct{ asked atomic.Int32 }

func (*interruptedLater) Deadline() (time.Time, bool) { return time.Time{}, false }

func (*interruptedLater) Value(any) any { return nil }

func (c *interruptedLater) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)

	return done
}

func (c *interruptedLater) Err() error {
	if c.asked.Add(1) == 1 {
		return nil
	}

	return context.Canceled
}

func TestAppRegisterOpensNoBrowserOnceInterrupted(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		// late says the interrupt comes as the page is printed, rather
		// than before register.
		late bool
		// listening says it comes between that check and the print.
		listening bool
	}{
		"before registering":     {},
		"while listening":        {listening: true},
		"as the page is printed": {late: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := context.WithCancel(t.Context())
			defer cancel()

			ctx, limits := github.NewRateLimits(parent)
			stderr := &onWrite{fn: func() {}}

			switch {
			case tt.late:
				stderr.fn = cancel
			case tt.listening:
				ctx = &interruptedLater{}
			default:
				cancel()
			}

			// Running a browser that isn't there warns, so an attempt shows.
			env := &Env{Stdout: io.Discard, Stderr: stderr, Lookup: func(string) (string, bool) { return "/nonexistent/browser", true }}
			s := &appSession{env: env, ctx: ctx, limits: limits, browse: true}

			_, _, err := s.register(&registration{name: "app"})
			s.browsers.Wait()

			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "nothing was registered: ") {
				t.Errorf("err = %v", err)
			}

			// Only Wait says this, so register got past Listen.
			if tt.listening && !strings.Contains(err.Error(), "waiting for GitHub") {
				t.Errorf("err = %v, want it from the wait", err)
			}

			got := stderr.got.String()
			if strings.Contains(got, "browser") {
				t.Errorf("opened a browser: %s", got)
			}

			if !tt.late && got != "" {
				t.Errorf("stderr = %s, want nothing", got)
			}
		})
	}
}
