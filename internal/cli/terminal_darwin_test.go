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

	t.Cleanup(func() {
		if err := master.Close(); err != nil {
			t.Error(err)
		}
	})

	for _, request := range []uintptr{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), request, 0); errno != 0 {
			t.Fatalf("ioctl %#x on /dev/ptmx: %v", request, errno)
		}
	}

	var name [128]byte

	// The pointer is converted in the call, as unsafe.Pointer has to be.
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, master.Fd(), unix.TIOCPTYGNAME,
		uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		t.Fatalf("naming the terminal of /dev/ptmx: %v", errno)
	}

	terminal, err := os.OpenFile(unix.ByteSliceToString(name[:]), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := terminal.Close(); err != nil {
			t.Error(err)
		}
	})

	return terminal
}
