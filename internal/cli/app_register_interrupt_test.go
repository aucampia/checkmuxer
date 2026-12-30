package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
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

func TestAppInstallPollSaysNothingWasSetWhenItsCallIsCutShort(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		interrupt, timeout bool
		want               error
	}{
		"interrupted":     {interrupt: true, want: context.Canceled},
		"timed out":       {timeout: true, want: context.DeadlineExceeded},
		"another failure": {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			parent, cancel := context.WithCancel(t.Context())
			defer cancel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tt.interrupt {
					w.WriteHeader(http.StatusInternalServerError)

					return
				}

				cancel()
				<-r.Context().Done()
			}))
			t.Cleanup(srv.Close)

			s, key := signingSession(parent, t, srv.URL)
			if tt.timeout {
				// Over at once, while the session's context lives on.
				s.installWait = time.Nanosecond
			}

			_, err := s.pollInstallation(&ghapp.App{ClientID: "Iv23test"}, key, "octo", "octo/tools")
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}

			if said := strings.HasSuffix(err.Error(), "; nothing was set on octo/tools"); said != (tt.want != nil) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

// The app an earlier create left unfinished is registered already.
func TestAppSaysNothingOfRegistrationOnceAnAppIsUnfinished(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	ctx, limits := github.NewRateLimits(ctx)
	s := &appSession{ctx: ctx, limits: limits}

	if err := s.nothingRegistered(&registration{unfinished: &ghapp.App{}}, context.Canceled); err.Error() != context.Canceled.Error() {
		t.Errorf("err = %v", err)
	}
}

func TestAppSaysNothingWasRegisteredAfterASecondInterrupt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	ctx, limits := github.NewRateLimits(ctx)
	s := &appSession{ctx: ctx, limits: limits}
	gaveUp := s.giveUp("stopped waiting for", "gh auth token")

	// What runApp makes of it, with go-github's error in place of the wait's.
	err := s.withGivenUp(s.nothingRegistered(nil, context.Canceled))
	if !errors.Is(err, gaveUp) || !strings.HasPrefix(err.Error(), "nothing was registered: ") {
		t.Errorf("err = %v", err)
	}
}
