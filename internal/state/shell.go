package state

import (
	"fmt"
	"os"
)

// CallingShell identifies the shell that reads this process's output, as
// $(...) does, or else its parent: "PID:START@HOST", or empty when it can't
// be told.
func CallingShell() string {
	pid := shellPID(os.Getppid())

	start, err := processStart(pid)
	if err != nil {
		return ""
	}

	return fmt.Sprintf("%d:%s@%s", pid, start, Hostname())
}
