package state

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"unsafe"

	"golang.org/x/sys/unix"
)

// What libproc's proc_pidfdinfo passes proc_info, and the struct pipe_fdinfo
// it fills, as <sys/proc_info.h> has them. libproc itself needs cgo.
const (
	procInfoCallPIDFDInfo = 3
	procPIDFDPipeInfo     = 6
	pipeFDInfoSize        = 184
	pipeHandleOffset      = 160
)

// stdoutPipe identifies the pipe pid's stdout writes to, if it is one.
func stdoutPipe(pid int) (string, bool) {
	var info [pipeFDInfoSize]byte

	//nolint:staticcheck // Apple's wrapper of it is in libproc, and releases are built without cgo.
	n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDFDInfo, uintptr(pid),
		procPIDFDPipeInfo, 1, uintptr(unsafe.Pointer(&info[0])), pipeFDInfoSize)
	if errno != 0 || n != pipeFDInfoSize {
		return "", false
	}

	return strconv.FormatUint(binary.NativeEndian.Uint64(info[pipeHandleOffset:]), 16), true
}

func parentPID(pid int) (int, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return 0, fmt.Errorf("reading process %d: %w", pid, err)
	}

	return int(info.Eproc.Ppid), nil
}
