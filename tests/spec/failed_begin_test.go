package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// noWait is well under the 10s that end and joining begins wait for a begin
// that is still running.
const noWait = 8 * time.Second

func refuseCheckRuns(onFail func()) githubfake.Failure {
	return githubfake.Failure{
		Method: http.MethodPost, PathPrefix: "/repos/octo/repo/check-runs",
		Status: http.StatusForbidden, OnFail: onFail,
	}
}

func TestEndDoesntWaitForACheckRunThatCouldntBeCreated(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(refuseCheckRuns(nil))
	env := spec.ActionsEnv(t, fake)

	start := time.Now()
	res := spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin d
		checkmuxer begin d
		checkmuxer end d 0
		checkmuxer end d 0
	`)

	if took := time.Since(start); took > noWait {
		t.Errorf("took %s, want end not to wait", took)
	}

	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "the check run was never created") {
		t.Errorf("result = %+v, want end to say the check run was never created", res)
	}
}

func TestEndAlreadyWaitingStopsWhenTheCheckRunCantBeCreated(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The refusal is held until end is waiting for the check run.
	fake.Fail(refuseCheckRuns(func() {
		deadline := time.Now().Add(noWait)
		for time.Now().Before(deadline) {
			records, _ := spec.Journal(t, env)
			if slices.ContainsFunc(records, func(r state.Record) bool { return r.Event == state.EventClosing }) {
				return
			}

			time.Sleep(10 * time.Millisecond)
		}

		t.Error("end never closed the session")
	}))

	start := time.Now()
	res := spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin d &
		until grep -qs '"event":"opened"' "$CHECKMUXER_STATE_DIR"/*/journal.jsonl; do sleep 0.05; done
		checkmuxer end d 0
		wait
	`)

	if took := time.Since(start); took > noWait {
		t.Errorf("took %s, want end to stop waiting once begin has failed", took)
	}

	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "the check run was never created") {
		t.Errorf("result = %+v, want end to say the check run was never created", res)
	}
}

func TestNoOneWaitsForACollectorThatCouldntStart(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// A file where the sessions' directories go, so begin can't make the
	// FIFOs. The first check makes the job's state directory.
	spec.Shell(t, spec.Options{Env: env}, `checkmuxer begin other; checkmuxer end other 0`)

	sessions, err := filepath.Glob(filepath.Join(env["CHECKMUXER_STATE_DIR"], "*", "sessions"))
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions directories = %v, %v", sessions, err)
	}

	if err := os.RemoveAll(sessions[0]); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(sessions[0], nil, 0o600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	res := spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin --fifo d
		checkmuxer begin --fifo d
		checkmuxer end d 0
		checkmuxer end d 0
	`)

	if took := time.Since(start); took > noWait {
		t.Errorf("took %s, want neither the joining begin nor end to wait", took)
	}

	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "could not start collecting output") {
		t.Errorf("result = %+v, want begin to say it couldn't start the collector", res)
	}

	runs := fake.CheckRuns()
	if len(runs) != 2 || runs[1].Conclusion != "success" {
		t.Errorf("check runs = %+v, want d completed", runs)
	}
}
