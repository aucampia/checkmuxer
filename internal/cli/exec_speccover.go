//go:build speccover

package cli

import (
	"fmt"
	"os"
	"runtime/coverage"
)

// Replacing the process skips what a normal exit does.
func init() {
	flushCoverage = func() {
		dir := os.Getenv("GOCOVERDIR")
		if dir == "" {
			return
		}

		if err := coverage.WriteMetaDir(dir); err != nil {
			fmt.Fprintf(os.Stderr, "speccover: %v\n", err)
		}

		if err := coverage.WriteCountersDir(dir); err != nil {
			fmt.Fprintf(os.Stderr, "speccover: %v\n", err)
		}
	}
}
