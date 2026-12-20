package state

import "golang.org/x/sys/unix"

// ProcessRuns says process pid on this host runs. One that has exited but
// isn't reaped yet doesn't, as in a container whose init doesn't reap
// orphans, where kill(pid, 0) still finds it.
func ProcessRuns(pid int) bool {
	return unix.Kill(pid, 0) == nil && !zombie(pid)
}
