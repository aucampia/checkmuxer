package state

// shellPID is the parent: macOS has no /proc to tell a shell's forks by.
func shellPID(pid int) int { return pid }
