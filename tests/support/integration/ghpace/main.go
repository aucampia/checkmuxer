// Command ghpace runs the real gh, paced for the integration tests: one at a
// time, each starting at least CHECKMUXER_IT_GH_SPACING after the last one
// ended, at most CHECKMUXER_IT_GH_MAX in a run, and recording a rate limit so
// the remaining tests are skipped rather than run. Nothing is retried.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var rateLimited = regexp.MustCompile(`(?i)rate limit|abuse detection`)

func main() {
	os.Exit(run())
}

func run() int {
	realGH := os.Getenv("CHECKMUXER_IT_GH_REAL")
	dir := os.Getenv("CHECKMUXER_IT_STATE")

	spacing, err := time.ParseDuration(os.Getenv("CHECKMUXER_IT_GH_SPACING"))
	if err != nil {
		return fail("CHECKMUXER_IT_GH_SPACING: %v", err)
	}

	maxCalls, err := strconv.Atoi(os.Getenv("CHECKMUXER_IT_GH_MAX"))
	if err != nil {
		return fail("CHECKMUXER_IT_GH_MAX: %v", err)
	}

	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fail("%v", err)
	}
	defer lock.Close()

	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return fail("%v", err)
	}

	if _, err := os.Stat(filepath.Join(dir, "rate-limited")); err == nil {
		return fail("a gh run hit GitHub's rate limit earlier, so no more run")
	}

	count, last, err := readState(filepath.Join(dir, "state"))
	if err != nil {
		return fail("%v", err)
	}

	if count >= maxCalls {
		return fail("this run made %d gh calls, its most; a test may be looping", count)
	}

	if wait := time.Until(last.Add(spacing)); wait > 0 {
		time.Sleep(wait)
	}

	var stderr bytes.Buffer

	cmd := exec.Command(realGH, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, io.MultiWriter(os.Stderr, &stderr)
	runErr := cmd.Run()

	// Without its state, the next run would neither wait nor count this one.
	if err := writeState(filepath.Join(dir, "state"), count+1, time.Now()); err != nil {
		return fail("%v", err)
	}

	appendLog(filepath.Join(dir, "calls.log"), os.Args[1:], runErr)

	if runErr != nil && rateLimited.Match(stderr.Bytes()) {
		if err := os.WriteFile(filepath.Join(dir, "rate-limited"), stderr.Bytes(), 0o600); err != nil {
			return fail("recording the rate limit: %v", err)
		}
	}

	if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
		return exitErr.ExitCode()
	}

	if runErr != nil {
		return fail("%v", runErr)
	}

	return 0
}

// readState reads the calls made and when the last ended, none before the
// first call.
func readState(path string) (int, time.Time, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, time.Time{}, nil
	}

	if err != nil {
		return 0, time.Time{}, err
	}

	count, nanos, _ := strings.Cut(strings.TrimSpace(string(data)), " ")

	n, err := strconv.Atoi(count)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("%s: %w", path, err)
	}

	ns, err := strconv.ParseInt(nanos, 10, 64)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("%s: %w", path, err)
	}

	return n, time.Unix(0, ns), nil
}

func writeState(path string, count int, last time.Time) error {
	return os.WriteFile(path, fmt.Appendf(nil, "%d %d\n", count, last.UnixNano()), 0o600)
}

func appendLog(path string, args []string, err error) {
	f, ferr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if ferr != nil {
		return
	}
	defer f.Close()

	status := "ok"
	if err != nil {
		status = err.Error()
	}

	_, _ = fmt.Fprintf(f, "%s gh %s: %s\n", time.Now().Format(time.RFC3339), strings.Join(args, " "), status)
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "ghpace: "+format+"\n", args...)

	return 1
}
