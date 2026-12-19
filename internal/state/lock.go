package state

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const lockFile = "lock"

// Lock takes the job's exclusive lock, waiting for it, and returns the
// function that releases it.
func (j Journal) Lock() (func() error, error) {
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return nil, err
	}

	//nolint:gocritic // A lock file, never written; O_RDWR, since flock over NFS takes an exclusive lock only on a file open for writing.
	f, err := os.OpenFile(filepath.Join(j.Dir, lockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}

	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}

	if err != nil {
		return nil, errors.Join(&os.PathError{Op: "flock", Path: f.Name(), Err: err}, f.Close())
	}

	// Closing the file releases the lock.
	return f.Close, nil
}
