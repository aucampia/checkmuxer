package state

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// shellPID skips the forks a shell makes for $(...), which write to the same
// pipe as this process, as when the command in it has a redirect. A subshell
// that runs the $(...) doesn't, so it counts as a shell of its own.
func shellPID(pid int) int {
	out, err := os.Readlink("/proc/self/fd/1")
	if err != nil || !strings.HasPrefix(out, "pipe:") {
		return pid
	}

	for pid > 1 {
		if to, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/1", pid)); err != nil || to != out {
			break
		}

		fields, err := procStat(pid)
		if err != nil {
			break
		}

		// fields[1] is field 4, the parent's pid.
		parent, err := strconv.Atoi(string(fields[1]))
		if err != nil {
			break
		}

		pid = parent
	}

	return pid
}
