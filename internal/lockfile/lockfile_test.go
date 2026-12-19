package lockfile_test

import (
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/lockfile"
)

func TestOneHolderAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")

	a, err := lockfile.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	b, err := lockfile.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if err := lockfile.Flock(a, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("first lock: %v", err)
	}

	if err := lockfile.Flock(b, unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
		t.Errorf("second lock = %v, want EWOULDBLOCK", err)
	}
}
