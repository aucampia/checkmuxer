package state

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// stdoutPipe identifies the pipe pid's stdout writes to, if it is one.
func stdoutPipe(pid int) (string, bool) {
	to, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/1", pid))

	return to, err == nil && strings.HasPrefix(to, "pipe:")
}

func parentPID(pid int) (int, error) {
	fields, err := procStat(pid)
	if err != nil {
		return 0, err
	}

	// fields[1] is field 4, the parent's pid.
	return strconv.Atoi(string(fields[1]))
}
