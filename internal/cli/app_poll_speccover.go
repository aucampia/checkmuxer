//go:build speccover

package cli

import "time"

// The spec tests would otherwise sleep out every poll.
func init() {
	pollInterval = 100 * time.Millisecond
}
