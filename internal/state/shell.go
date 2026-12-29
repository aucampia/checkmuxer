package state

import (
	"fmt"
	"os"
)

// ReadingShell identifies the shell that reads this process's output, as
// $(...) does, or else its parent: "PID:START@HOST", or empty when it can't
// be told. It is only for output that a $(...) captures: a script's own
// pipe is shared by its shell and whatever started it.
func ReadingShell() string { return shellID(shellPID(os.Getppid())) }

// ParentShell identifies the parent process, as ReadingShell does.
func ParentShell() string { return shellID(os.Getppid()) }

func shellID(pid int) string {
	start, err := processStart(pid)
	if err != nil {
		return ""
	}

	return fmt.Sprintf("%d:%s@%s", pid, start, Hostname())
}
