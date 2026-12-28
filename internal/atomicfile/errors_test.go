package atomicfile_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

func TestWriteFileFails(t *testing.T) {
	t.Parallel()

	tests := map[string]func(dir string) string{
		"its directory is a file": func(dir string) string { return filepath.Join(dir, "file", "x") },
		// The temporary file's name is longer than the file's.
		"the name is too long":    func(dir string) string { return filepath.Join(dir, strings.Repeat("n", 250)) },
		"the path is a directory": func(dir string) string { return filepath.Join(dir, "sub") },
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "file"), []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := atomicfile.WriteFile(path(dir), []byte("new")); err == nil {
				t.Fatal("WriteFile succeeded")
			}

			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 2 {
				t.Errorf("entries = %v, %v, want only file and sub", entries, err)
			}

			if got, err := os.ReadFile(filepath.Join(dir, "file")); err != nil || string(got) != "old" {
				t.Errorf("file = %q, %v, want it left as it was", got, err)
			}
		})
	}
}
