// Package lockfile opens the files checkmuxer takes flock locks on, which
// are never written.
package lockfile

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// Open opens the lock file at path, making it, mode 0600, if it isn't there.
func Open(path string) (*os.File, error) {
	//nolint:gocritic // Never written; O_RDWR, since flock over NFS takes an exclusive lock only on a file open for writing.
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

// Flock is unix.Flock on f, tried again when a signal interrupts it.
func Flock(f *os.File, how int) error {
	for {
		err := unix.Flock(int(f.Fd()), how)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
