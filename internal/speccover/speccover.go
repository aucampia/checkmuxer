// Package speccover gives each run of a checkmuxer built for the spec tests'
// coverage a GOCOVERDIR of its own. main imports it only with the speccover
// build tag, which tests/support/spec builds with.
//
// A coverage-built program writes its meta-data file on every run, as Go's
// check for an existing one never matches, through a temporary file named
// after the time in nanoseconds but not the process. Two checkmuxers that
// start together in one GOCOVERDIR can pick the same name, and the one whose
// rename then finds the file gone prints "coverage meta-data emit failed"
// to stderr, which the spec tests see.
//
// Go writes the meta-data file from main's init, after the init of every
// package main imports, so this init can still move a run elsewhere: when
// GOCOVERDIR is the directory the spec tests gave, it makes a directory
// under it and runs checkmuxer again, in place, with that one. The spec
// helpers move the files back into the tests' directory once they are done.
package speccover

import (
	"fmt"
	"os"
	"syscall"
)

// CoverDirVar names the directory the spec tests give checkmuxer as
// GOCOVERDIR, an absolute path.
const CoverDirVar = "CHECKMUXER_SPEC_COVERDIR"

// RunDirPrefix starts the name of each run's directory.
const RunDirPrefix = "run-"

func init() {
	base := os.Getenv(CoverDirVar)
	if base == "" || os.Getenv("GOCOVERDIR") != base {
		return
	}

	if err := reexec(base); err != nil {
		fmt.Fprintf(os.Stderr, "speccover: %v\n", err)
		os.Exit(1)
	}
}

func reexec(base string) error {
	dir, err := os.MkdirTemp(base, RunDirPrefix)
	if err != nil {
		return err
	}

	if err := os.Setenv("GOCOVERDIR", dir); err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}

	return syscall.Exec(exe, os.Args, os.Environ())
}
