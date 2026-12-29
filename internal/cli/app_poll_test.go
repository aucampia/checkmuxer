//go:build !speccover

package cli

import (
	"testing"
	"time"
)

// The spec tests run a checkmuxer that polls faster, so only this holds the
// shipped interval.
func TestShippedPollInterval(t *testing.T) {
	t.Parallel()

	if pollInterval != 5*time.Second {
		t.Errorf("pollInterval = %v, want 5s", pollInterval)
	}
}
