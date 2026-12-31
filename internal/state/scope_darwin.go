package state

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// sZomb is SZOMB in <sys/proc.h>, the p_stat of a process that has exited
// but isn't reaped yet.
const sZomb = 5

// zombie says pid has exited but isn't reaped yet.
func zombie(pid int) bool {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)

	return err == nil && info.Proc.P_pid == int32(pid) && info.Proc.P_stat == sZomb
}

func processStart(pid int) (string, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", fmt.Errorf("reading process %d: %w", pid, err)
	}

	if info.Proc.P_pid != int32(pid) {
		return "", fmt.Errorf("no process %d", pid)
	}

	t := info.Proc.P_starttime

	return fmt.Sprintf("%d.%06d", t.Sec, t.Usec), nil
}
