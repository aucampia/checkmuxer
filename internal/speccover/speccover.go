// Package speccover gives each process of a checkmuxer built for the spec
// tests' coverage a GOCOVERDIR of its own. main imports it only with the
// speccover build tag, which tests/support/spec builds with.
//
// A coverage-built program writes its meta-data file on every run, as Go's
// check for an existing one never matches, through a temporary file named
// after the time in nanoseconds but not the process. Two checkmuxers that
// start together in one GOCOVERDIR can pick the same name, and the one whose
// rename then finds the file gone prints "coverage meta-data emit failed"
// to stderr, which the spec tests see.
//
// Go writes the meta-data file from main's init, after the init of every
// package main imports, so this init can still move a process elsewhere: it
// makes a directory beside the GOCOVERDIR it was given, or under it when that
// isn't one of these, and runs checkmuxer again, in place, with that one. A
// marker holding the process id tells the process that has been moved from
// its descendants, which inherit both the marker and the new GOCOVERDIR, or
// have the marker removed, and so get a directory of their own too. The
// directories are named RunDirPrefix and a number; task test links their
// files into the one directory go tool covdata reads once the tests are done,
// so that a process that outlives the tests still has its coverage counted.
package speccover

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// RunDirPrefix starts the name of each process's directory.
const RunDirPrefix = "run-"

const markerVar = "CHECKMUXER_SPEC_COVER_PID"

func init() {
	dir := os.Getenv("GOCOVERDIR")
	if dir == "" || os.Getenv(markerVar) == strconv.Itoa(os.Getpid()) {
		return
	}

	if err := reexec(dir); err != nil {
		fmt.Fprintf(os.Stderr, "speccover: %v\n", err)
		os.Exit(1)
	}
}

func reexec(dir string) error {
	if strings.HasPrefix(filepath.Base(dir), RunDirPrefix) {
		dir = filepath.Dir(dir)
	}

	own, err := os.MkdirTemp(dir, RunDirPrefix)
	if err != nil {
		return err
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}

	// Not appended to the environment as it is: a variable that is in it
	// twice reads as its first value.
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GOCOVERDIR=") || strings.HasPrefix(kv, markerVar+"=")
	})
	env = append(env, "GOCOVERDIR="+own, markerVar+"="+strconv.Itoa(os.Getpid()))

	return syscall.Exec(exe, os.Args, env)
}
