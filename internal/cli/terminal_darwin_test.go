package cli

import (
	"os"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openTerminal opens a terminal that nothing writes to, so a read of it
// blocks. On macOS the end /dev/ptmx opens isn't one, so it is the other.
func openTerminal(t *testing.T) *os.File {
	t.Helper()

	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}

	t.Cleanup(func() { _ = master.Close() })

	var name [128]byte

	for _, ioctl := range []struct{ request, arg uintptr }{
		{unix.TIOCPTYGRANT, 0},
		{unix.TIOCPTYUNLK, 0},
		{unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))},
	} {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), ioctl.request, ioctl.arg); errno != 0 {
			t.Fatalf("ioctl %#x on /dev/ptmx: %v", ioctl.request, errno)
		}
	}

	terminal, err := os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = terminal.Close() })

	return terminal
}
