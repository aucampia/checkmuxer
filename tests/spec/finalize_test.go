package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

func TestFinalizeSaysWhatAStoppedCollectorCouldntEcho(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The collector echoes to begin's stdout, a pipe whose reader has
	// exited, and stops on its own once the shell, its scope, is gone,
	// with no end.
	res := spec.Run(t, spec.Options{Env: env}, "bash", "-c", `
		checkmuxer begin --fifo --job-log live docs | true
		echo kept >"$(checkmuxer fifo docs stdout)"
	`)
	if res.ExitCode != 0 || res.TimedOut {
		t.Fatalf("result = %+v", res)
	}

	deadline := time.Now().Add(10 * time.Second)

	for !collectorStopped(t, env) {
		if time.Now().After(deadline) {
			t.Fatal("the collector never recorded that it stopped")
		}

		time.Sleep(50 * time.Millisecond)
	}

	fin := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	if fin.ExitCode != 0 || !strings.Contains(fin.Stderr, "the collector couldn't keep or echo all the output") {
		t.Errorf("finalize = %+v, want it to say the collector couldn't echo", fin)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "cancelled" || !strings.Contains(run.Output.Text, "kept") {
		t.Errorf("check run = %+v, want cancelled with the output kept", run)
	}
}

func collectorStopped(t *testing.T, env spec.Env) bool {
	t.Helper()

	records, _ := spec.Journal(t, env)

	return slices.ContainsFunc(records, func(r state.Record) bool { return r.Event == state.EventCollectorStopped })
}

// leaveNamespacesOpen leaves a check run open without a namespace and in
// each of linux and macos.
func leaveNamespacesOpen(t *testing.T, env spec.Env) {
	t.Helper()

	wantExit(t, spec.Shell(t, spec.Options{Env: env}, `
		set -e
		checkmuxer begin lint
		checkmuxer begin --namespace linux lint
		checkmuxer begin --namespace macos lint
	`), 0)
}

func wantStatuses(t *testing.T, fake *githubfake.Server, statuses map[string]string) {
	t.Helper()

	for name, status := range statuses {
		if run := checkRunNamed(t, fake, name); run.Status != status {
			t.Errorf("%s is %s, want %s", name, run.Status, status)
		}
	}
}

func TestFinalizeStaysInItsNamespace(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := spec.ActionsEnv(t, fake).With("GITHUB_STEP_SUMMARY", summary)
	leaveNamespacesOpen(t, env)

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--namespace", "linux"), 0)
	wantStatuses(t, fake, map[string]string{"lint": "in_progress", "linux/lint": "completed", "macos/lint": "in_progress"})

	text := readFile(t, summary)
	wantContains(t, "summary", text, "## Checks: linux\n")
	wantContains(t, "summary", text, "[linux/lint]")
	wantLacks(t, "summary", text, "macos")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, `"macos"`)
	wantContains(t, "stderr", res.Stderr, "--all-namespaces")
	wantLacks(t, "stderr", res.Stderr, `"linux"`)
	wantStatuses(t, fake, map[string]string{"lint": "completed", "macos/lint": "in_progress"})
	wantContains(t, "summary", readFile(t, summary), "## Checks\n")
}

func TestFinalizeAllNamespaces(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := spec.ActionsEnv(t, fake).With("GITHUB_STEP_SUMMARY", summary)
	leaveNamespacesOpen(t, env)

	// The variable is silenced.
	env = env.With("CHECKMUXER_NAMESPACE", "linux")

	for range 2 {
		wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--all-namespaces"), 0)
	}

	wantStatuses(t, fake, map[string]string{"lint": "completed", "linux/lint": "completed", "macos/lint": "completed"})

	var headings []string
	for line := range strings.Lines(readFile(t, summary)) {
		if strings.HasPrefix(line, "## ") {
			headings = append(headings, strings.TrimSpace(line))
		}
	}

	want := []string{"## Checks", "## Checks: linux", "## Checks: macos"}
	if !slices.Equal(headings, want) {
		t.Errorf("headings = %q, want %q", headings, want)
	}

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--all-namespaces", "--namespace", "linux")
	wantExit(t, res, 2)
}

// The legs of a matrix share GITHUB_JOB, so those that set no namespace and
// run one after another in one state directory share a journal.
func TestFinalizeSummarisesOnlyTheChecksSinceTheLastFinalize(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	for _, leg := range []string{"first", "second"} {
		summary := filepath.Join(t.TempDir(), "summary.md")
		legEnv := env.With("GITHUB_STEP_SUMMARY", summary)

		spec.Checkmuxer(t, spec.Options{Env: legEnv}, "run", "--name", leg, "--", "true")
		spec.Checkmuxer(t, spec.Options{Env: legEnv}, "finalize")
		spec.Checkmuxer(t, spec.Options{Env: legEnv}, "finalize")

		data, err := os.ReadFile(summary)
		if err != nil {
			t.Fatalf("%s leg: %v", leg, err)
		}

		if got := string(data); strings.Count(got, "## Checks") != 1 || strings.Count(got, "\n- ") != 1 ||
			!strings.Contains(got, "["+leg+"]") {
			t.Errorf("%s leg's step summary = %q, want its check alone, once", leg, got)
		}
	}
}

func TestFinalizeWarnsOfChecksLeftOpenAfterANamespaceWasFinalized(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--namespace", "linux", "--name", "done", "--", "true")
	spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--namespace", "linux")

	killed := spec.StartCheckmuxer(t, spec.Options{Env: env}, "run", "--namespace", "linux", "--name", "killed", "--", "sleep", "60")
	t.Cleanup(func() { killed.KillSession(); killed.Wait() })

	journal := state.Journal{Dir: filepath.Join(env["CHECKMUXER_STATE_DIR"], "42-1-validate", "ns", "linux")}
	created := func() int {
		records, _ := journal.Read()

		return len(slices.DeleteFunc(records, func(r state.Record) bool { return r.Event != state.EventCreated }))
	}

	deadline := time.Now().Add(15 * time.Second)
	for created() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("check runs = %+v, want two recorded", fake.CheckRuns())
		}

		time.Sleep(50 * time.Millisecond)
	}

	killed.KillSession()
	killed.Wait()

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize")
	if !strings.Contains(res.Stderr, `left open in the namespaces "linux"`) {
		t.Errorf("finalize's stderr = %q, want a warning of linux", res.Stderr)
	}
}
