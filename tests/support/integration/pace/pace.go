// Package pace paces the integration tests' calls to GitHub, through gh or
// straight to the API, one at a time, each starting at least a spacing after
// the last one ended, at most a number of them in a run, and records a rate
// limit, after which no call is made. The state is in files in a directory,
// shared by every process of the run.
package pace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// RateLimitedFile is the file in the state directory that says, once a
// call hit a rate limit, which.
const RateLimitedFile = "rate-limited"

// Call is one call to GitHub, holding the run's lock until it ends.
type Call struct {
	dir   string
	lock  *os.File
	count int
}

// Begin waits for the run's turn to call GitHub: it takes the run's lock,
// refuses once a call hit a rate limit or the run made maxCalls, and waits
// until spacing after the last call ended.
func Begin(dir string, spacing time.Duration, maxCalls int) (*Call, error) {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}

	c := &Call{dir: dir, lock: lock}

	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return nil, errors.Join(err, lock.Close())
	}

	if _, err := os.Stat(filepath.Join(dir, RateLimitedFile)); err == nil {
		return nil, errors.Join(errors.New("a call hit GitHub's rate limit earlier, so no more is made"), c.unlock())
	}

	count, last, err := readState(filepath.Join(dir, "state"))
	if err != nil {
		return nil, errors.Join(err, c.unlock())
	}

	if count >= maxCalls {
		return nil, errors.Join(fmt.Errorf("this run made %d calls to GitHub, its most; a test may be looping", count), c.unlock())
	}

	c.count = count

	if wait := time.Until(last.Add(spacing)); wait > 0 {
		<-time.After(wait)
	}

	return c, nil
}

// End records the call, what as the log names it, and its outcome:
// rateLimited, when not empty, says the call hit a rate limit. It releases
// the run's lock.
func (c *Call) End(what string, outcome error, rateLimited string) error {
	// Without its state, the next call would neither wait nor count this one.
	err := writeState(filepath.Join(c.dir, "state"), c.count+1, time.Now())

	appendLog(filepath.Join(c.dir, "calls.log"), what, outcome)

	if rateLimited != "" {
		err = errors.Join(err, os.WriteFile(filepath.Join(c.dir, RateLimitedFile), []byte(rateLimited), 0o600))
	}

	return errors.Join(err, c.unlock())
}

func (c *Call) unlock() error {
	return errors.Join(unix.Flock(int(c.lock.Fd()), unix.LOCK_UN), c.lock.Close())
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
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, fmt.Appendf(nil, "%d %d\n", count, last.UnixNano()), 0o600); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

// appendLog logs the call, best effort: the log is for whoever looks into a
// run, and the state counts the call either way.
func appendLog(path, what string, outcome error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}

	status := "ok"
	if outcome != nil {
		status = outcome.Error()
	}

	_, err = fmt.Fprintf(f, "%s %s: %s\n", time.Now().Format(time.RFC3339), what, status)

	if err := errors.Join(err, f.Close()); err != nil {
		fmt.Fprintf(os.Stderr, "pace: logging %s: %v\n", what, err)
	}
}
