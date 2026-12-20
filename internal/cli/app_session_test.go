package cli

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/aucampia/checkmuxer/internal/github"
)

func TestWithRateLimit(t *testing.T) {
	t.Parallel()

	keyLost := errors.New("writing the key to a file failed, so it is lost")

	for _, tt := range []struct {
		name string
		err  func(rl error) error
		// want lists the errors the result is to hold; wantOnly says it is
		// the rate limit alone.
		want     []error
		wantOnly bool
	}{
		{name: "none", err: func(error) error { return nil }, wantOnly: true},
		{name: "the rate limit", err: func(rl error) error { return fmt.Errorf("listing: %w", rl) }, want: []error{}},
		{name: "the cancelled context", err: func(error) error { return fmt.Errorf("nothing was registered: %w", context.Canceled) }, wantOnly: true},
		{name: "another failure", err: func(error) error { return keyLost }, want: []error{keyLost}},
		{
			name: "the cancelled context joined to another failure",
			err:  func(error) error { return errors.Join(context.Canceled, keyLost) },
			want: []error{keyLost},
		},
		{
			name: "the cancelled context wrapped with another failure",
			err: func(error) error {
				return fmt.Errorf("storing the key failed (%w), and so did writing it (%w)", context.Canceled, keyLost)
			},
			want: []error{keyLost},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, limits := github.NewRateLimits(t.Context())
			rl := limits.Report(&github.RateLimitError{Call: "GET /x"})
			s := &appSession{ctx: ctx, limits: limits}

			got := s.withRateLimit(tt.err(rl))
			if !errors.Is(got, rl) {
				t.Errorf("%v doesn't hold the rate limit", got)
			}

			if tt.wantOnly && got.Error() != rl.Error() {
				t.Errorf("got %v, want the rate limit alone", got)
			}

			for _, w := range tt.want {
				if !errors.Is(got, w) {
					t.Errorf("%v doesn't hold %v", got, w)
				}
			}
		})
	}
}
