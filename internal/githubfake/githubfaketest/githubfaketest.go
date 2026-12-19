// Package githubfaketest starts the fake GitHub API for a test.
package githubfaketest

import (
	"net"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

// New starts a fake on a free port of 127.0.0.1 and stops it when the test
// ends.
func New(tb testing.TB, cfg githubfake.Config) *githubfake.Server {
	tb.Helper()

	l, err := (&net.ListenConfig{}).Listen(tb.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatal(err)
	}

	s := githubfake.NewUnstarted(cfg)
	stop := s.Start(l)
	tb.Cleanup(func() {
		if err := stop(); err != nil {
			tb.Error(err)
		}
	})

	return s
}
