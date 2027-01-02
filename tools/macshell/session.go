//go:build unix

package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

const (
	workflow = "macos-shell.yml"
	// GitHub drops a job that no runner took after 15 minutes, which happens
	// when macOS runners are scarce.
	maxDispatches = 8
	// In a row, before waiting for a runner is given up.
	maxFailedPolls = 5
	archARM        = "arm64"
	archIntel      = "x86_64"
)

var pollInterval = 10 * time.Second

// destinationPattern is what the session's artifact may name: it is only a
// place to connect to, so nothing in it can become an option of ssh.
var destinationPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._=+:-]*@uptermd\.upterm\.dev$`)

type session struct {
	runID       int64
	destination string
	dir         string
}

type workflowRun struct {
	ID     int64  `json:"databaseId"`
	Status string `json:"status"`
	Title  string `json:"displayTitle"`
}

// session returns the running session, starting one if there is none.
func (c *client) session(ctx context.Context) (session, error) {
	state, err := stateDir()
	if err != nil {
		return session{}, err
	}

	for dispatches := 0; ; {
		run, err := c.findRun(ctx, state, &dispatches)
		if err != nil {
			return session{}, err
		}

		s, err := c.connection(ctx, state, run)
		if !errors.Is(err, errNoRunner) {
			return s, err
		}

		fmt.Fprintln(c.stderr, "macshell: no runner took the job")

		// The run can still be listed as active for a moment.
		if err := sleep(ctx, pollInterval); err != nil {
			return session{}, err
		}
	}
}

// findRun returns the run to use, starting one if there is none. A lock keeps
// tasks that start at once from starting one each.
func (c *client) findRun(ctx context.Context, state string, dispatches *int) (int64, error) {
	unlock, err := lock(ctx, filepath.Join(state, "lock"), func() {
		fmt.Fprintln(c.stderr, "macshell: waiting for another task to find the session")
	})
	if err != nil {
		return 0, err
	}
	defer unlock()

	active, err := c.usableRuns(ctx)
	if err != nil {
		return 0, err
	}

	if len(active) == 0 {
		switch {
		case c.noStart:
			return 0, errRunEnded
		case *dispatches == maxDispatches:
			return 0, fmt.Errorf("%w: no runner took the job in %d runs of %s", errGaveUp, *dispatches, workflow)
		}

		*dispatches++

		removeOldRuns(state)

		fmt.Fprintf(c.stderr, "macshell: starting a session; waiting for an %s macOS runner\n", cmp.Or(c.arch, archIntel))

		if active, err = c.dispatch(ctx); err != nil {
			return 0, err
		}
	} else if active[0].Status != "in_progress" {
		fmt.Fprintln(c.stderr, "macshell: waiting for a runner for the session already started")
	}

	return active[0].ID, nil
}

// removeOldRuns removes what was kept about sessions that must have ended.
func removeOldRuns(state string) {
	dirs, _ := filepath.Glob(filepath.Join(state, "run-*")) //nolint:errcheck // The pattern is good.

	for _, dir := range dirs {
		// A run waits a day for a runner at most, and then lasts 6 hours.
		if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > 48*time.Hour {
			removeAll(dir)
		}
	}
}

// activeRuns lists the workflow's runs that haven't ended, running ones first.
func (c *client) activeRuns(ctx context.Context) ([]workflowRun, error) {
	// Only runs started by hand on main: a pull request can change the
	// workflow to upload a connection of its own, which would get the code.
	var out []byte

	var err error

	// A wait for a runner mustn't end because GitHub once answered 502.
	for failed := 0; ; {
		out, err = c.gh(ctx, "run", "list", "--workflow", workflow, "--event", "workflow_dispatch",
			"--branch", "main", "--limit", "100", "--json", "databaseId,status,displayTitle")
		if err == nil {
			break
		}

		if failed++; failed == maxFailedPolls {
			return nil, err
		}

		if err := sleep(ctx, pollInterval/5); err != nil {
			return nil, err
		}
	}

	var runs, running, waiting []workflowRun
	if err := json.Unmarshal(out, &runs); err != nil {
		return nil, fmt.Errorf("gh run list: %w", err)
	}

	for _, r := range runs {
		switch r.Status {
		case "completed":
		case "in_progress":
			running = append(running, r)
		default:
			waiting = append(waiting, r)
		}
	}

	return append(running, waiting...), nil
}

// usableRuns are the active runs of the architecture asked for, and without
// one those that run, or wait for an Intel runner.
func (c *client) usableRuns(ctx context.Context) ([]workflowRun, error) {
	active, err := c.activeRuns(ctx)

	return slices.DeleteFunc(active, func(r workflowRun) bool {
		if c.arch == "" {
			return r.Status != "in_progress" && !strings.HasSuffix(r.Title, "("+archIntel+")")
		}

		return !strings.HasSuffix(r.Title, "("+c.arch+")")
	}), err
}

func (c *client) dispatch(ctx context.Context) ([]workflowRun, error) {
	if _, err := c.gh(ctx, "workflow", "run", workflow, "--ref", "main", "-f", "arch="+cmp.Or(c.arch, archIntel)); err != nil {
		return nil, err
	}

	// The run takes a moment to be listed.
	for range 30 {
		if err := sleep(ctx, pollInterval/5); err != nil {
			return nil, err
		}

		active, err := c.usableRuns(ctx)
		if err != nil || len(active) > 0 {
			return active, err
		}
	}

	return nil, fmt.Errorf("%w: the run that was started isn't listed", errGaveUp)
}

var (
	errNoRunner = errors.New("no runner took the job")
	errRunEnded = errors.New("the session's run ended without a session")
	errGaveUp   = errors.New("no session could be started")
)

// connection waits for the run to upload where to connect to.
func (c *client) connection(ctx context.Context, state string, runID int64) (session, error) {
	id := strconv.FormatInt(runID, 10)
	dir := filepath.Join(state, "run-"+id)
	s := session{runID: runID, dir: dir}
	file := filepath.Join(dir, "session.json")

	for failed := 0; ; {
		data, err := os.ReadFile(file)
		if err == nil {
			s.destination, err = destination(data)

			return s, err
		}

		if !errors.Is(err, os.ErrNotExist) {
			return s, err
		}

		err = c.poll(ctx, id, file)

		switch {
		case errors.Is(err, errNoRunner) || errors.Is(err, errRunEnded):
			return s, err
		case err != nil:
			// Such as GitHub answering 502.
			if failed++; failed == maxFailedPolls || ctx.Err() != nil {
				return s, err
			}
		default:
			failed = 0
		}

		// poll downloads it once it is there.
		if _, err := os.Stat(file); err == nil {
			continue
		}

		if err := sleep(ctx, pollInterval); err != nil {
			return s, err
		}
	}
}

// poll downloads the run's session.json if it has uploaded it, and otherwise
// checks that it may still.
func (c *client) poll(ctx context.Context, id, file string) error {
	count, err := c.gh(ctx, "api", "repos/{owner}/{repo}/actions/runs/"+id+"/artifacts", "--jq", ".total_count")
	if err != nil {
		return err
	}

	if strings.TrimSpace(string(count)) == "0" {
		return c.stillRunning(ctx, id)
	}

	temp, err := os.MkdirTemp("", "macshell-download-")
	if err != nil {
		return err
	}
	defer removeAll(temp)

	if _, err := c.gh(ctx, "run", "download", id, "--name", "session", "--dir", temp); err != nil {
		return err
	}

	data, err := os.ReadFile(filepath.Join(temp, "session.json"))
	if err != nil {
		return err
	}

	return atomicfile.WriteFile(file, data)
}

func (c *client) stillRunning(ctx context.Context, id string) error {
	out, err := c.gh(ctx, "run", "view", id, "--json", "status,conclusion,url,jobs")
	if err != nil {
		return err
	}

	var run struct {
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		URL        string `json:"url"`
		Jobs       []struct {
			ID    int64      `json:"databaseId"`
			Steps []struct{} `json:"steps"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(out, &run); err != nil {
		return fmt.Errorf("gh run view: %w", err)
	}

	if run.Status != "completed" {
		return nil
	}

	// Cancelled by `task macos:stop`, say, which mustn't have another started.
	if run.Conclusion == "failure" && len(run.Jobs) == 1 && len(run.Jobs[0].Steps) == 0 {
		notes, err := c.gh(ctx, "api", "repos/{owner}/{repo}/check-runs/"+strconv.FormatInt(run.Jobs[0].ID, 10)+"/annotations", "--jq", ".[].message")
		if err != nil {
			return err
		}

		if strings.Contains(string(notes), "not acquired by Runner") {
			return errNoRunner
		}
	}

	return fmt.Errorf("%w (%s): %s", errRunEnded, run.Conclusion, run.URL)
}

func destination(data []byte) (string, error) {
	var info struct {
		SSHCommand string `json:"sshCommand"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return "", fmt.Errorf("session.json: %w", err)
	}

	dest, ok := strings.CutPrefix(info.SSHCommand, "ssh ")
	if !ok || !destinationPattern.MatchString(dest) {
		return "", fmt.Errorf("session.json: unexpected ssh command %q", info.SSHCommand)
	}

	return dest, nil
}

func (c *client) stop(ctx context.Context) error {
	active, err := c.activeRuns(ctx)
	if err != nil {
		return err
	}

	if len(active) == 0 {
		fmt.Fprintln(c.stderr, "macshell: no session is running")
	}

	var (
		stopped []int64
		failed  = map[int64]error{}
	)

	for _, r := range active {
		if _, err := c.gh(ctx, "run", "cancel", strconv.FormatInt(r.ID, 10)); err != nil {
			failed[r.ID] = err

			continue
		}

		fmt.Fprintf(c.stderr, "macshell: stopping run %d\n", r.ID)
		stopped = append(stopped, r.ID)
	}

	// A run being cancelled still looks like a session until it has ended.
	for len(stopped) > 0 {
		if err := sleep(ctx, pollInterval/5); err != nil {
			return err
		}

		if active, err = c.activeRuns(ctx); err != nil {
			return err
		}

		stopped = slices.DeleteFunc(stopped, func(id int64) bool {
			return !slices.ContainsFunc(active, func(r workflowRun) bool { return r.ID == id })
		})
	}

	if len(failed) == 0 {
		return nil
	}

	// A run can end by itself before it is cancelled.
	if active, err = c.activeRuns(ctx); err != nil {
		return err
	}

	var errs []error

	for _, r := range active {
		errs = append(errs, failed[r.ID])
	}

	return errors.Join(errs...)
}

func (c *client) gh(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stderr = c.stderr

	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		return nil, fmt.Errorf("gh %s: %w", strings.Join(args, " "), err)
	}

	return out, nil
}
