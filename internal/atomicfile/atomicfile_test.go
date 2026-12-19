package atomicfile_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

func TestWriteFileReplacesWhole(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "file")

	for _, data := range []string{"a longer first version", "second"} {
		if err := atomicfile.WriteFile(path, []byte(data)); err != nil {
			t.Fatal(err)
		}

		got, err := os.ReadFile(path)
		if err != nil || string(got) != data {
			t.Fatalf("os.ReadFile = %q, %v; want %q", got, err, data)
		}
	}

	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("os.Stat = %v, %v; want mode 0600", info, err)
	}

	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("os.ReadDir = %v, %v; want only the file", entries, err)
	}
}
