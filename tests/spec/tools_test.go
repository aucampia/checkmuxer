package spec_test

import (
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// toolExample says how to run one tool's example in examples/, and what
// it should report.
type toolExample struct {
	// requires are the programs the example needs.
	requires []string
	// example is the directory in examples/.
	example string
	// env is added to the environment, such as mise's trust.
	env func(dir string) []string
	// setup runs in each copy of the example before it is used, such as
	// to install its dependencies.
	setup []string
	// all runs every check in the example.
	all []string
	// checks are the check runs all makes, each with text its output holds.
	checks map[string]string
	// failTool is a fake tool to fail, failing failChecks.
	failTool   string
	failChecks []string
	// session runs one check that uses begin and end, for the parallel and
	// cancelled runs, which are left out without it; sessionTool is a fake
	// tool it calls.
	session     []string
	sessionName string
	sessionTool string
	// pipefailShell, when set, is the shell whose set -o pipefail the
	// example needs.
	pipefailShell []string
}

const failText = "1 problem found"

const docsDone = "sphinx-build -b doctest docs build/doctest: all checks passed"

// docsChecks are the checks every example makes of several commands,
// which fail with uv.
func docsChecks() []string { return []string{"docs", "docs-fifo", "docs-eval"} }

// exampleChecks are the checks every example makes, each with text its
// output holds, so that their reports match.
func exampleChecks() map[string]string {
	checks := map[string]string{
		"lint":             "ruff check .: all checks passed",
		"typecheck":        "mypy src: all checks passed",
		"test-unit":        "pytest tests/unit: all checks passed",
		"test-integration": "pytest tests/integration: all checks passed",
		"shellcheck":       "shellcheck --severity=error scripts/build.sh scripts/release.sh: all checks passed",
	}
	for _, name := range docsChecks() {
		checks[name] = docsDone
	}

	return checks
}

func runToolExample(t *testing.T, tool toolExample) {
	t.Helper()

	spec.Require(t, tool.requires...)

	if tool.pipefailShell != nil {
		requirePipefail(t, tool.pipefailShell)
	}

	t.Run("every check passes", func(t *testing.T) {
		t.Parallel()
		tool.checkAll(t, nil)
	})

	t.Run("a failing tool fails its checks", func(t *testing.T) {
		t.Parallel()
		tool.checkAll(t, spec.Fail(tool.failTool))
	})

	t.Run("outside Actions only the tool runs", func(t *testing.T) {
		t.Parallel()
		tool.checkPassthrough(t)
	})

	t.Run("the same check twice at once in one session", func(t *testing.T) {
		t.Parallel()

		if tool.session == nil {
			t.Skip("the example has no check made of several commands")
		}
		tool.checkTwiceInOneSession(t)
	})

	t.Run("the same check at once in two sessions", func(t *testing.T) {
		t.Parallel()

		if tool.session == nil {
			t.Skip("the example has no check made of several commands")
		}
		tool.checkInTwoSessions(t)
	})

	t.Run("a cancelled run never reports success", func(t *testing.T) {
		t.Parallel()

		if tool.session == nil {
			t.Skip("the example has no check made of several commands")
		}

		tool.checkCancelled(t)
	})

	t.Run("a run killed between begin and end", func(t *testing.T) {
		t.Parallel()

		if tool.session == nil {
			t.Skip("the example has no check made of several commands")
		}
		tool.checkKilled(t)
	})
}

func (tool toolExample) options(t *testing.T, env spec.Env, extra []string) spec.Options {
	t.Helper()

	dir := spec.Example(t, tool.example)
	env = env.With(extra...)

	if tool.env != nil {
		env = env.With(tool.env(dir)...)
	}

	opts := spec.Options{Env: env, Dir: dir, Path: []string{spec.ExampleTools()}}

	if tool.setup != nil {
		if res := spec.Run(t, opts, tool.setup...); res.TimedOut || res.ExitCode != 0 {
			t.Fatalf("setting up the example: %+v", res)
		}
	}

	return opts
}

func (tool toolExample) checkAll(t *testing.T, fail []string) {
	t.Helper()

	fake := spec.Fake(t)
	res := spec.Run(t, tool.options(t, spec.ActionsEnv(t, fake), fail), tool.all...)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if (res.ExitCode != 0) != (fail != nil) {
		t.Errorf("exit code = %d, want it to say whether a tool failed; result %+v", res.ExitCode, res)
	}

	runs := byName(t, fake)

	if got, want := slices.Sorted(maps.Keys(runs)), slices.Sorted(maps.Keys(tool.checks)); !slices.Equal(got, want) {
		t.Fatalf("check runs %v, want %v", got, want)
	}

	for name, text := range tool.checks {
		run := runs[name]

		want := "success"
		if fail != nil && slices.Contains(tool.failChecks, name) {
			want, text = "failure", failText
		}

		if run.Status != "completed" || run.Conclusion != want || run.Updates != 1 {
			t.Errorf("%s: %s, %s after %d updates, want %s once", name, run.Status, run.Conclusion, run.Updates, want)
		}

		if !strings.Contains(run.Output.Text, text) {
			t.Errorf("%s: output text %q, want %q", name, run.Output.Text, text)
		}

		if !strings.Contains(res.Stdout+res.Stderr, text) {
			t.Errorf("%s: job log lacks %q:\n%s\n%s", name, text, res.Stdout, res.Stderr)
		}
	}
}

func (tool toolExample) checkPassthrough(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	env := spec.LocalEnv(t)
	opts := tool.options(t, env, spec.Fail(tool.failTool))
	res := spec.Run(t, opts, tool.all...)

	if res.TimedOut || res.ExitCode == 0 || !strings.Contains(res.Stdout+res.Stderr, failText) {
		t.Errorf("result = %+v, want the failing tool's output and a non-zero exit code", res)
	}

	if len(fake.Requests()) != 0 || len(spec.StateFiles(t, env)) != 0 {
		t.Error("API requests or state outside Actions")
	}
}

func (tool toolExample) checkTwiceInOneSession(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	opts := tool.options(t, spec.ActionsEnv(t, fake), nil)
	cmd := shellJoin(tool.session)
	res := spec.Run(t, opts, "sh", "-c", cmd+" & "+cmd+" & wait")

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	runs := fake.CheckRuns()
	if len(runs) == 0 || len(runs) > 2 {
		t.Fatalf("check runs = %d, want one shared or one each", len(runs))
	}

	for _, run := range runs {
		if run.Name != tool.sessionName || run.Status != "completed" || run.Conclusion != "success" || run.Updates != 1 {
			t.Errorf("check run = %+v, want %s completed once as success", run, tool.sessionName)
		}
	}

	checkJournal(t, opts.Env)
}

func (tool toolExample) checkInTwoSessions(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	var wg sync.WaitGroup

	for _, fail := range [][]string{nil, spec.Fail(tool.sessionTool)} {
		wg.Go(func() {
			res := spec.Run(t, tool.options(t, env, fail), tool.session...)
			if res.TimedOut {
				t.Errorf("timed out: %+v", res)
			}
		})
	}

	wg.Wait()

	runs := fake.CheckRuns()
	if len(runs) != 2 {
		t.Fatalf("check runs = %+v, want one for each session", runs)
	}

	conclusions := make([]string, 0, len(runs))

	for _, run := range runs {
		conclusions = append(conclusions, run.Conclusion)

		if run.Updates != 1 {
			t.Errorf("check run %d updated %d times, want once", run.ID, run.Updates)
		}

		if (run.Conclusion == "failure") != strings.Contains(run.Output.Text, failText) {
			t.Errorf("check run %d is %s with output %q, which holds another session's output", run.ID, run.Conclusion, run.Output.Text)
		}
	}

	if slices.Sort(conclusions); !slices.Equal(conclusions, []string{"failure", "success"}) {
		t.Errorf("conclusions = %v, want one success and one failure", conclusions)
	}

	checkJournal(t, env)
}

// startSlow starts the session check with its tool slowed down, and
// waits for its check run.
func (tool toolExample) startSlow(t *testing.T, fake *githubfake.Server) (*spec.Process, spec.Options) {
	t.Helper()

	opts := tool.options(t, spec.ActionsEnv(t, fake), []string{"CHECKMUXER_EXAMPLE_SLOW", tool.sessionTool})
	proc := spec.Start(t, opts, tool.session...)

	deadline := time.Now().Add(15 * time.Second)
	for len(fake.CheckRuns()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no check run was created")
		}

		time.Sleep(50 * time.Millisecond)
	}

	time.Sleep(300 * time.Millisecond)

	return proc, opts
}

// checkCancelled interrupts the run as Ctrl-C does, then as a cancelled
// job's runner does with SIGTERM. A check run may stay open, for finalize
// to cancel, but must never report success.
func (tool toolExample) checkCancelled(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	proc, _ := tool.startSlow(t, fake)

	if err := proc.SignalGroup(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	// Once the tool has exited, its process group is gone: ESRCH.
	time.AfterFunc(3*time.Second, func() {
		if err := proc.SignalGroup(syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Error(err)
		}
	})

	if res := proc.Wait(); res.TimedOut {
		t.Fatalf("timed out after SIGINT and SIGTERM: %+v", res)
	}

	for _, run := range fake.CheckRuns() {
		if run.Status == "completed" && run.Conclusion != "cancelled" {
			t.Errorf("check run %q completed as %s after a cancel, want cancelled or left open", run.Name, run.Conclusion)
		}
	}
}

func (tool toolExample) checkKilled(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	proc, opts := tool.startSlow(t, fake)

	proc.KillSession()

	if res := proc.Wait(); res.TimedOut {
		t.Fatalf("timed out after the kill: %+v", res)
	}

	// The check run stays open until finalize, in step 5. Until then, no
	// collector may be left running and the journal must still parse.
	deadline := time.Now().Add(10 * time.Second)

	for {
		records := checkJournal(t, opts.Env)
		if collectorsStopped(records) {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("a collector was still running 10s after its session was killed")
		}

		time.Sleep(100 * time.Millisecond)
	}
}

func collectorsStopped(records []state.Record) bool {
	running := map[string]bool{}

	for _, r := range records {
		switch r.Event {
		case state.EventCollector:
			running[r.Key] = true
		case state.EventCollectorStopped:
			delete(running, r.Key)
		}
	}

	return len(running) == 0
}

func checkJournal(t *testing.T, env spec.Env) []state.Record {
	t.Helper()

	records, errs := spec.Journal(t, env)
	if len(errs) != 0 {
		t.Errorf("journal errors: %v", errs)
	}

	return records
}

func byName(t *testing.T, fake *githubfake.Server) map[string]githubfake.CheckRun {
	t.Helper()

	runs := map[string]githubfake.CheckRun{}

	for _, run := range fake.CheckRuns() {
		if _, dup := runs[run.Name]; dup {
			t.Errorf("two check runs named %q", run.Name)
		}

		runs[run.Name] = run
	}

	return runs
}

func shellJoin(argv []string) string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}

	return strings.Join(quoted, " ")
}

// requirePipefail skips a test whose shell lacks set -o pipefail.
func requirePipefail(t *testing.T, shell []string) {
	t.Helper()

	spec.Require(t, shell[0])

	if err := exec.Command(shell[0], append(shell[1:], "-c", "set -o pipefail")...).Run(); err != nil {
		t.Skipf("%v has no set -o pipefail", shell)
	}
}
