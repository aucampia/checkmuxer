// Package spec sets up and drives checkmuxer for the spec tests: it builds
// the binary, starts the fake GitHub API, gives checkmuxer a GitHub Actions
// environment, runs it and the tools it is used with, and reads the
// examples from docs/usage.md and the sections of other docs. Assertions stay
// in the spec tests.
package spec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/speccover"
)

var binary, ghStubDir, repoRoot, coverDir string

// CoverDirVar names the directory, an absolute path, that a checkmuxer built
// for coverage writes its coverage data to; unset, it isn't built for
// coverage.
const CoverDirVar = "CHECKMUXER_SPEC_COVERDIR"

var sourcesRead sync.Once

// Build builds checkmuxer into a temporary directory, for TestMain, and
// returns a function that removes it.
func Build() (func() error, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return nil, errors.New("can't find the spec helpers' source")
	}

	repoRoot = filepath.Join(filepath.Dir(file), "..", "..", "..")

	dir, err := os.MkdirTemp("", "checkmuxer-spec-")
	if err != nil {
		return nil, err
	}

	binary = filepath.Join(dir, "checkmuxer")
	coverDir = os.Getenv(CoverDirVar)

	if err := buildCheckmuxer(); err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}

	ghStubDir = filepath.Join(dir, "ghstub")

	if err := goBuild("build", "-o", filepath.Join(ghStubDir, "gh"), "./tests/support/spec/ghstub"); err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}

	return func() error { return errors.Join(gatherCoverage(), os.RemoveAll(dir)) }, nil
}

// buildCheckmuxer builds checkmuxer as binary, for coverage when coverDir is
// set, with speccover, so that each run has a GOCOVERDIR of its own.
func buildCheckmuxer() error {
	// Not with -race even when the tests are: a race-built checkmuxer starts
	// so slowly that the spec tests, which run it hundreds of times, take
	// minutes in CI.
	args := []string{"build", "-o", binary}
	if coverDir != "" {
		args = append(args, "-tags=speccover", "-cover", "-covermode=atomic", "-coverpkg=./...")
	}

	return goBuild(append(args, ".")...)
}

func goBuild(args ...string) error {
	cmd := exec.CommandContext(context.Background(), "go", args...)
	cmd.Dir = repoRoot

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, output)
	}

	return nil
}

// gatherCoverage moves the coverage data of each run's GOCOVERDIR, which
// speccover made, into coverDir, where go tool covdata reads it. Every run
// writes the same meta-data file, and its counter files have names of their
// own. A directory a run that is still going writes to is left there.
func gatherCoverage() error {
	if coverDir == "" {
		return nil
	}

	runs, err := filepath.Glob(filepath.Join(coverDir, speccover.RunDirPrefix+"*"))
	if err != nil {
		return err
	}

	var errs []error

	for _, run := range runs {
		files, err := os.ReadDir(run)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		for _, f := range files {
			if err := os.Rename(filepath.Join(run, f.Name()), filepath.Join(coverDir, f.Name())); err != nil {
				errs = append(errs, err)
			}
		}

		if err := os.Remove(run); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// readSources reads the Go sources the binaries are built from, once, from
// within a test. go test keys a cached result on the files a test opens, not
// those the go build in TestMain reads, so without this a change to
// internal/cli would leave a stale cached pass.
func readSources(t *testing.T) {
	t.Helper()

	sourcesRead.Do(func() {
		// The gh stub is built from tests, which the walk leaves out.
		for _, root := range []string{repoRoot, filepath.Join(repoRoot, "tests", "support", "spec", "ghstub")} {
			if err := walkSources(root); err != nil {
				t.Fatalf("reading the sources: %v", err)
			}
		}
	})
}

func walkSources(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "tests" || name == "examples") {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum" {
			_, err = os.ReadFile(path) //nolint:gosec // Paths from walking the repository.
		}

		return err
	})
}

// Binary is the checkmuxer the spec tests run, as they run it.
func Binary() string { return binary }
