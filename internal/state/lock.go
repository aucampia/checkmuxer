package state

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/lockfile"
)

const lockFile = "lock"

// Lock takes the job's exclusive lock, waiting for it, and returns the
// function that releases it.
func (j Journal) Lock() (func() error, error) {
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return nil, err
	}

	f, err := lockfile.Open(filepath.Join(j.Dir, lockFile))
	if err != nil {
		return nil, err
	}

	if err := lockfile.Flock(f, unix.LOCK_EX); err != nil {
		return nil, errors.Join(&os.PathError{Op: "flock", Path: f.Name(), Err: err}, f.Close())
	}

	// Closing the file releases the lock.
	return f.Close, nil
}
