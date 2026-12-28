package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func wantExit(t *testing.T, res spec.Result, code int) {
	t.Helper()

	if res.ExitCode != code || res.TimedOut {
		t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", res.ExitCode, code, res.Stdout, res.Stderr)
	}
}

func wantContains(t *testing.T, what, got string, wants ...string) {
	t.Helper()

	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%.2000s", what, w, got)
		}
	}
}

func wantLacks(t *testing.T, what, got string, lacks ...string) {
	t.Helper()

	for _, l := range lacks {
		if strings.Contains(got, l) {
			t.Errorf("%s has %q:\n%.2000s", what, l, got)
		}
	}
}

func onlyCheckRun(t *testing.T, fake *githubfake.Server) githubfake.CheckRun {
	t.Helper()

	runs := fake.CheckRuns()
	if len(runs) != 1 {
		t.Fatalf("check runs = %+v, want exactly one", runs)
	}

	return runs[0]
}

var installMsg = regexp.MustCompile(`Required user action: install the app \S+ there, on`)

func skipAsRoot(t *testing.T) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes")
	}
}

// waitForCollectors waits for the collectors the journal under env names
// to exit, so none writes into a directory the test is removing.
func waitForCollectors(t *testing.T, env spec.Env) {
	t.Helper()

	records, _ := spec.Journal(t, env)
	deadline := time.Now().Add(spec.DefaultTimeout)

	for _, r := range records {
		for r.Event == state.EventCollector && r.PID > 1 && r.Host == state.Hostname() && state.ProcessRuns(r.PID) {
			if time.Now().After(deadline) {
				t.Fatalf("collector %d still runs", r.PID)
			}

			time.Sleep(10 * time.Millisecond)
		}
	}
}

func journalLines(t *testing.T, records ...state.Record) string {
	t.Helper()

	journal := state.Journal{Dir: t.TempDir()}
	for _, r := range records {
		if err := journal.Append(r); err != nil {
			t.Fatal(err)
		}
	}

	data, err := os.ReadFile(filepath.Join(journal.Dir, "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// otherCheckmuxer is a directory with a checkmuxer that isn't the one
// under test.
func otherCheckmuxer(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "checkmuxer"), []byte("#!/bin/sh\n"), 0o700); err != nil { //nolint:gosec // An executable stub.
		t.Fatal(err)
	}

	return dir
}
