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

// shellPID skips the forks a shell makes for $(...), which write to the same
// pipe as this process, as when the command in it has a redirect. A subshell
// that runs the $(...) doesn't, so it counts as a shell of its own.
func shellPID(pid int) int {
	out, ok := stdoutPipe(os.Getpid())
	if !ok {
		return pid
	}

	for pid > 1 {
		if to, ok := stdoutPipe(pid); !ok || to != out {
			break
		}

		parent, err := parentPID(pid)
		if err != nil {
			break
		}

		pid = parent
	}

	return pid
}
