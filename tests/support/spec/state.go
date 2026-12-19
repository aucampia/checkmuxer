package spec

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aucampia/checkmuxer/internal/state"
)

// Journal reads the journal under the state directory env gives.
func Journal(t *testing.T, env Env) ([]state.Record, []error) {
	t.Helper()

	var (
		records []state.Record
		errs    []error
	)

	dirs, err := filepath.Glob(filepath.Join(env["CHECKMUXER_STATE_DIR"], "*"))
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range dirs {
		r, e := state.Journal{Dir: dir}.Read()
		records = append(records, r...)
		errs = append(errs, e...)
	}

	return records, errs
}

// StateFiles lists every file under the state directory env gives.
func StateFiles(t *testing.T, env Env) []string {
	t.Helper()

	var files []string

	if err := filepath.WalkDir(env["CHECKMUXER_STATE_DIR"], func(path string, d os.DirEntry, err error) error {
		// A file deleted while the walk runs, or no state directory, has
		// nothing to list.
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}

		if err != nil {
			return err
		}

		if !d.IsDir() {
			files = append(files, path)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	return files
}
