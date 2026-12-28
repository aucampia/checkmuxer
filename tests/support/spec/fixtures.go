package spec

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Fixture copies tests/spec/testdata/NAME to a directory of the test's
// own, so runs in parallel don't share files, and returns it.
func Fixture(t *testing.T, name string) string {
	t.Helper()

	dst := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dst, fixtureFiles{os.DirFS(filepath.Join(repoRoot, "tests", "spec", "testdata", name))}); err != nil {
		t.Fatal(err)
	}

	return dst
}

// fixtureFiles leaves out what running a fixture in place leaves behind,
// such as checkmuxer's state, whose FIFOs os.CopyFS can't copy.
type fixtureFiles struct{ fs.FS }

func (f fixtureFiles) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)

	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		return slices.Contains([]string{".cache", ".task"}, e.Name()) || (!e.Type().IsRegular() && !e.IsDir())
	}), err
}

// FakeTools is the PATH entry for the fake tools the fixtures call:
// lint, prepare and build, each printing NAME: done.
func FakeTools() string {
	return filepath.Join(repoRoot, "tests", "support", "spec", "bin")
}

// Fail is the environment that makes the named fake tools fail, printing
// NAME: 1 problem found.
func Fail(tools ...string) []string {
	return []string{"CHECKMUXER_SPEC_FAIL", strings.Join(tools, ",")}
}

// Slow is the environment that makes the named fake tools take a minute.
func Slow(tools ...string) []string {
	return []string{"CHECKMUXER_SPEC_SLOW", strings.Join(tools, ",")}
}

// SlowStarted is Slow, also making the slow fake tools leave a file in
// dir as they start, for WaitForAFile.
func SlowStarted(dir string, tools ...string) []string {
	return append(Slow(tools...), "CHECKMUXER_SPEC_STARTED", dir)
}

// WaitForSlow is the environment that makes the slow fake tools leave a
// file in dir as they start, and the named fake tools wait for n such
// files before they run, so they fail only once the slow ones have started.
func WaitForSlow(dir string, n int, tools ...string) []string {
	return []string{
		"CHECKMUXER_SPEC_STARTED", dir,
		"CHECKMUXER_SPEC_WAIT", strings.Join(tools, ","),
		"CHECKMUXER_SPEC_WAIT_FOR", strconv.Itoa(n),
	}
}
