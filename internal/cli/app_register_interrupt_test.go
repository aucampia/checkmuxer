package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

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

func TestAppRegisterOpensNoBrowserOnceInterrupted(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		// late says the interrupt comes as the page is printed, rather
		// than before register.
		late bool
	}{
		"before registering":     {},
		"as the page is printed": {late: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := context.WithCancel(t.Context())
			defer cancel()

			ctx, limits := github.NewRateLimits(parent)
			stderr := &onWrite{fn: func() {}}

			if tt.late {
				stderr.fn = cancel
			} else {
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
