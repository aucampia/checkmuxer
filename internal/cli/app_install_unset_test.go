package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

func TestAppInstallSaysNothingWasSetWhenInterruptedAtEnter(t *testing.T) {
	t.Parallel()

	// The other end of a terminal is one itself, and a read of it blocks.
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	defer terminal.Close()

	for want, at := range map[string]installSpot{
		"; nothing was set on octo/tools": {owner: "octo", repo: "octo/tools"},
		"; nothing was set on octo":       {owner: "octo"},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		ctx, limits := github.NewRateLimits(ctx)
		s := &appSession{env: &Env{Stdin: terminal, Stdout: io.Discard, Stderr: io.Discard}, ctx: ctx, limits: limits, apply: true}

		err := s.waitForInstall(&ghapp.App{Slug: "app"}, nil, at, false)
		if !errors.Is(err, context.Canceled) || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("err = %v, want it to end %q", err, want)
		}
	}
}

func TestAppSaysNothingWasSetOnlyOfAWaitCutShort(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		err         error
		interrupted bool
		said        bool
	}{
		"interrupted":     {err: context.Canceled, interrupted: true, said: true},
		"timed out":       {err: context.DeadlineExceeded, said: true},
		"another failure": {err: os.ErrPermission},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		if tt.interrupted {
			cancel()
		}

		ctx, limits := github.NewRateLimits(ctx)
		s := &appSession{ctx: ctx, limits: limits}

		got := s.nothingSet(tt.err, "octo")
		if !errors.Is(got, tt.err) || strings.HasSuffix(got.Error(), "; nothing was set on octo") != tt.said {
			t.Errorf("%s: err = %v", name, got)
		}
	}
}

func TestAppSaysNothingWasSetAfterASecondInterrupt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	ctx, limits := github.NewRateLimits(ctx)
	s := &appSession{ctx: ctx, limits: limits}
	gaveUp := s.giveUp("stopped waiting for", "gh auth token")

	err := s.withGivenUp(s.nothingSet(context.Canceled, "octo"))
	if !errors.Is(err, gaveUp) || !strings.HasSuffix(err.Error(), "; nothing was set on octo") {
		t.Errorf("err = %v", err)
	}
}
