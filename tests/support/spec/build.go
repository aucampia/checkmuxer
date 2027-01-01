// Package spec sets up and drives checkmuxer for the spec tests, and for
// internal/cli's command tests: it builds the binary, starts the fake GitHub
// API, gives checkmuxer a GitHub Actions environment, runs it and the tools
// it is used with, and reads the examples quoted in docs/ and the sections of
// other docs. Assertions stay in the tests.
package spec

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
)

var binary, ghStubDir, repoRoot, coverDir string

// CoverDirVar names the directory, an absolute path, that a checkmuxer built
// for coverage writes its coverage data to; unset, it isn't built for
// coverage.
const CoverDirVar = "CHECKMUXER_SPEC_COVERDIR"

// toolExecVar gives the -toolexec of the build for coverage, which
// tools/branchcover is, to count conditions too.
const toolExecVar = "CHECKMUXER_SPEC_TOOLEXEC"

// specTag is the build tag of the binaries built for the tests.
const specTag = "-tags=speccover"

var sourcesRead sync.Once

// Build builds checkmuxer into a temporary directory, for TestMain, and
// returns a function that removes it.
func Build() (func() error, error) {
	// Commands inherit an ignored SIGHUP, as under nohup, or SIGINT, as in a
	// script's background job, which would leave the tests that send them
	// nothing to interrupt. A caught one is reset in the commands.
	for _, sig := range []os.Signal{syscall.SIGHUP, syscall.SIGINT} {
		if signal.Ignored(sig) {
			signal.Notify(make(chan os.Signal, 1), sig)
		}
	}

	// The tests compare paths under the temporary directory with those
	// checkmuxer gives, which have no symlinks, unlike macOS's TMPDIR.
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return nil, err
	}

	if err := os.Setenv("TMPDIR", tmp); err != nil {
		return nil, err
	}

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

	return func() error { return os.RemoveAll(dir) }, nil
}

// buildCheckmuxer builds checkmuxer as binary, with speccover, which shortens
// its waits and, when built for coverage, which it is when coverDir is set,
// gives each run a GOCOVERDIR of its own.
func buildCheckmuxer() error {
	// Not with -race even when the tests are: a race-built checkmuxer starts
	// so slowly that the spec tests, which run it hundreds of times, take
	// minutes in CI.
	args := append([]string{"build", "-o", binary, specTag}, CoverFlags()...)

	return goBuild(append(args, ".")...)
}

// CoverFlags are the go build flags, from the module's root, for a program
// whose runs write coverage data, or none when CoverDirVar is unset. The program
// has to import internal/speccover with the speccover tag.
func CoverFlags() []string {
	if os.Getenv(CoverDirVar) == "" {
		return nil
	}

	flags := []string{specTag, "-cover", "-covermode=atomic", "-coverpkg=./..."}

	// Unset, one in GOFLAGS stays.
	if toolExec := os.Getenv(toolExecVar); toolExec != "" {
		flags = append(flags, "-toolexec="+toolExec)
	}

	return flags
}

func goBuild(args ...string) error {
	cmd := exec.CommandContext(context.Background(), "go", args...)
	cmd.Dir = repoRoot

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go %s: %w\n%s", strings.Join(args, " "), err, output)
	}

	return nil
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

// Binary is the checkmuxer Build built, which the tests run.
func Binary() string { return binary }
