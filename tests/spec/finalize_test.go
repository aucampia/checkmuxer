package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// leaveChecksOpen reports one check run that completes, one whose run is
// killed, and one from a begin --fifo that never ends, whose shell stays
// alive so its collector keeps running. It returns the shell.
func leaveChecksOpen(t *testing.T, env spec.Env, fake *githubfake.Server) *spec.Process {
	t.Helper()

	if res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "done", "--", "true"); res.ExitCode != 0 {
		t.Fatalf("run: %+v", res)
	}

	killed := spec.StartCheckmuxer(t, spec.Options{Env: env}, "run", "--name", "killed", "--", "sleep", "60")

	written := filepath.Join(t.TempDir(), "written")
	open := spec.Start(t, spec.Options{Env: env.With("WRITTEN", written)}, "sh", "-c", `
		checkmuxer begin --fifo left-open
		echo "written before the end" >>"$(checkmuxer fifo left-open stdout)"
		touch "$WRITTEN"
		sleep 60
	`)

	deadline := time.Now().Add(15 * time.Second)
	for len(fake.CheckRuns()) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("check runs = %+v, want three", fake.CheckRuns())
		}

		time.Sleep(50 * time.Millisecond)
	}

	spec.WaitForFile(t, written)

	time.Sleep(500 * time.Millisecond)
	killed.KillSession()
	killed.Wait()

	return open
}

func checkRunNamed(t *testing.T, fake *githubfake.Server, name string) githubfake.CheckRun {
	t.Helper()

	for _, run := range fake.CheckRuns() {
		if run.Name == name {
			return run
		}
	}

	t.Fatalf("no check run %q in %+v", name, fake.CheckRuns())

	return githubfake.CheckRun{}
}

func TestFinalizeCancelsTheCheckRunsTheJobLeftOpen(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	open := leaveChecksOpen(t, env, fake)

	t.Cleanup(func() { open.KillSession(); open.Wait() })

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	if res.ExitCode != 0 {
		t.Fatalf("finalize: %+v", res)
	}

	if run := checkRunNamed(t, fake, "done"); run.Conclusion != "success" || run.Updates != 1 {
		t.Errorf("done = %+v, want left as it was", run)
	}

	if run := checkRunNamed(t, fake, "killed"); run.Status != "completed" || run.Conclusion != "cancelled" {
		t.Errorf("killed = %+v, want cancelled", run)
	}

	run := checkRunNamed(t, fake, "left-open")
	if run.Status != "completed" || run.Conclusion != "cancelled" {
		t.Errorf("left-open = %+v, want cancelled", run)
	}

	if !strings.Contains(run.Output.Text, "written before the end") {
		t.Errorf("left-open's output text = %q, want what was written before finalize", run.Output.Text)
	}

	records, _ := spec.Journal(t, env)

	stopped := false
	for _, r := range records {
		stopped = stopped || r.Event == state.EventCollectorStopped
	}

	if !stopped {
		t.Error("finalize left the open session's collector running")
	}
}

func TestFinalizeTwiceChangesNothingTheSecondTime(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := spec.ActionsEnv(t, fake).With("GITHUB_STEP_SUMMARY", summary)
	open := leaveChecksOpen(t, env, fake)

	t.Cleanup(func() { open.KillSession(); open.Wait() })

	spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	before := len(fake.Requests())

	if res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize"); res.ExitCode != 0 {
		t.Fatalf("second finalize: %+v", res)
	}

	if after := len(fake.Requests()); after != before {
		t.Errorf("the second finalize made %d API requests, want none", after-before)
	}

	if data := readFile(t, summary); strings.Count(data, "## Checks") != 1 {
		t.Errorf("summary = %q, want it written once", data)
	}
}

func TestFinalizeWritesTheStepSummary(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := spec.ActionsEnv(t, fake).With("GITHUB_STEP_SUMMARY", summary)

	if err := os.WriteFile(summary, []byte("written by an earlier step\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	open := leaveChecksOpen(t, env, fake)

	t.Cleanup(func() { open.KillSession(); open.Wait() })

	if res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize"); res.ExitCode != 0 {
		t.Fatalf("finalize: %+v", res)
	}

	data, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}

	text := string(data)
	if !strings.HasPrefix(text, "written by an earlier step\n") {
		t.Errorf("summary = %q, want finalize's appended to what was there", text)
	}

	for name, conclusion := range map[string]string{"done": "✅", "killed": "🚫", "left-open": "🚫"} {
		run := checkRunNamed(t, fake, name)
		want := regexp.MustCompile(`(?m)^- ` + conclusion + ` \[` + name + `\]\(https://github\.example/octo/repo/runs/` +
			strconv.FormatInt(run.ID, 10) + `\): ` + run.Conclusion + ` in [0-9.]+(ms|s|m[0-9.]*s)$`)

		if !want.MatchString(text) {
			t.Errorf("summary lacks a line matching %s:\n%s", want, text)
		}
	}
}

func TestFinalizeOutsideActionsDoesNothing(t *testing.T) {
	t.Parallel()

	summary := filepath.Join(t.TempDir(), "summary.md")
	env := spec.LocalEnv(t).With("GITHUB_STEP_SUMMARY", summary)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	if res.ExitCode != 0 || res.Stdout != "" {
		t.Errorf("finalize = %+v, want exit code 0 and no output", res)
	}

	if _, err := os.Stat(summary); err == nil {
		t.Error("finalize wrote a step summary outside Actions")
	}

	if files := spec.StateFiles(t, env); len(files) != 0 {
		t.Errorf("finalize left state outside Actions: %v", files)
	}
}

func TestFinalizeExitsZeroWhenGitHubFails(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	open := leaveChecksOpen(t, env, fake)

	t.Cleanup(func() { open.KillSession(); open.Wait() })

	fake.Fail(githubfake.Failure{Method: http.MethodPatch, PathPrefix: "/repos/", Times: 100, Status: http.StatusUnprocessableEntity})

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	if res.ExitCode != 0 {
		t.Errorf("finalize = %+v, want exit code 0", res)
	}

	if !strings.Contains(res.Stderr, "::warning::") {
		t.Errorf("stderr = %q, want a warning", res.Stderr)
	}
}
