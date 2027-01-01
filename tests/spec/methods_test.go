package spec_test

import (
	"errors"
	"maps"
	"os/exec"
	"runtime"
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

// fixture says how to run a fixture in tests/spec/testdata/ that makes
// checks with the integration methods, and what it should report. Its
// checks call the fake tools: style runs lint, a name of its own, so a
// check named after its command can't pass for one named by its runner;
// the others run prepare then build, as a check of several commands.
type fixture struct {
	// requires are the programs the fixture needs.
	requires []string
	// dir is the directory in tests/spec/testdata/.
	dir string
	// env is added to the environment, such as mise's trust.
	env func(dir string) []string
	// all runs every check in the fixture, carrying on after a failure.
	all []string
	// checks are the check runs all makes. style's output holds lint's,
	// the others' build's.
	checks []string
	// session runs the named check, one that uses begin and end, for the
	// cases of several sessions and of cancelled and killed runs.
	session func(name string) []string
	// sessions are the checks those cases run.
	sessions []string
}

// The fake tool that fails, and so fails every check but style, and is
// slowed to cancel a run.
const failTool = "build"

const failText = "build: 1 problem found"

func passText(check string) string {
	if check == "style" {
		return "lint: done"
	}

	return "build: done"
}

func runFixture(t *testing.T, fx fixture) {
	t.Helper()

	spec.Require(t, fx.requires...)

	t.Run("every check passes", func(t *testing.T) {
		t.Parallel()
		fx.checkAll(t, "")
	})

	t.Run("a failing tool fails its checks", func(t *testing.T) {
		t.Parallel()
		fx.checkAll(t, failTool)
	})

	t.Run("a failing first command fails its checks and stops them", func(t *testing.T) {
		t.Parallel()
		fx.checkAll(t, "prepare")
	})

	t.Run("outside Actions only the tool runs", func(t *testing.T) {
		t.Parallel()
		fx.checkPassthrough(t)
	})

	for _, name := range fx.sessions {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			argv := fx.session(name)

			t.Run("the same check twice at once in one session", func(t *testing.T) {
				t.Parallel()
				fx.checkTwiceInOneSession(t, name, argv)
			})

			t.Run("the same check at once in two sessions", func(t *testing.T) {
				t.Parallel()
				fx.checkInTwoSessions(t, argv)
			})

			t.Run("a cancelled run never reports success", func(t *testing.T) {
				t.Parallel()
				fx.checkCancelled(t, argv)
			})

			t.Run("a run killed between begin and end", func(t *testing.T) {
				t.Parallel()
				fx.checkKilled(t, argv)
			})
		})
	}
}

func (fx fixture) options(t *testing.T, env spec.Env, extra []string) spec.Options {
	t.Helper()

	dir := spec.Fixture(t, fx.dir)
	env = env.With(extra...)

	if fx.env != nil {
		env = env.With(fx.env(dir)...)
	}

	return spec.Options{Env: env, Dir: dir, Path: []string{spec.FakeTools()}}
}

// checkAll runs every check with the fake tool named fail failing, or
// none when it is empty.
func (fx fixture) checkAll(t *testing.T, fail string) {
	t.Helper()

	var env []string
	if fail != "" {
		env = spec.Fail(fail)
	}

	fake := spec.Fake(t)
	res := spec.Run(t, fx.options(t, spec.ActionsEnv(t, fake), env), fx.all...)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if (res.ExitCode != 0) != (fail != "") {
		t.Errorf("exit code = %d, want it to say whether a tool failed; result %+v", res.ExitCode, res)
	}

	runs := byName(t, fake)

	if got, want := slices.Sorted(maps.Keys(runs)), slices.Sorted(slices.Values(fx.checks)); !slices.Equal(got, want) {
		t.Fatalf("check runs %v, want %v", got, want)
	}

	for _, name := range fx.checks {
		run := runs[name]

		want, text := "success", passText(name)
		if fail != "" && name != "style" {
			want, text = "failure", fail+": 1 problem found"
		}

		if fail == "prepare" && name != "style" && strings.Contains(run.Output.Text, "build: done") {
			t.Errorf("%s: output text %q, want build not run after prepare failed", name, run.Output.Text)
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

func (fx fixture) checkPassthrough(t *testing.T) {
	t.Helper()

	fake := spec.Fake(t)
	env := spec.LocalEnv(t)
	opts := fx.options(t, env, spec.Fail(failTool))
	res := spec.Run(t, opts, fx.all...)

	if res.TimedOut || res.ExitCode == 0 || !strings.Contains(res.Stdout+res.Stderr, failText) {
		t.Errorf("result = %+v, want the failing tool's output and a non-zero exit code", res)
	}

	if len(fake.Requests()) != 0 || len(spec.StateFiles(t, env)) != 0 {
		t.Error("API requests or state outside Actions")
	}
}

func (fx fixture) checkTwiceInOneSession(t *testing.T, name string, argv []string) {
	t.Helper()

	fake := spec.Fake(t)
	opts := fx.options(t, spec.ActionsEnv(t, fake), nil)
	cmd := shellJoin(argv)
	res := spec.Run(t, opts, "sh", "-c", cmd+" & "+cmd+" & wait")

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	runs := fake.CheckRuns()
	if len(runs) == 0 || len(runs) > 2 {
		t.Fatalf("check runs = %d, want one shared or one each", len(runs))
	}

	for _, run := range runs {
		if run.Name != name || run.Status != "completed" || run.Conclusion != "success" || run.Updates != 1 {
			t.Errorf("check run = %+v, want %s completed once as success", run, name)
		}
	}

	checkJournal(t, opts.Env)
}

func (fx fixture) checkInTwoSessions(t *testing.T, argv []string) {
	t.Helper()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	var wg sync.WaitGroup

	for _, fail := range [][]string{nil, spec.Fail(failTool)} {
		wg.Go(func() {
			res := spec.Run(t, fx.options(t, env, fail), argv...)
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

// startSlow starts a session check with its build slowed down, and waits
// for the build to start, so a signal lands in it rather than in begin or
// a $(checkmuxer fifo ...) before it, which a busy machine can make take
// hundreds of milliseconds.
func (fx fixture) startSlow(t *testing.T, fake *githubfake.Server, argv []string) (*spec.Process, spec.Options) {
	t.Helper()

	started := t.TempDir()
	opts := fx.options(t, spec.ActionsEnv(t, fake), spec.SlowStarted(started, failTool))
	proc := spec.Start(t, opts, argv...)

	spec.WaitForAFile(t, started)

	return proc, opts
}

// checkCancelled interrupts the run as Ctrl-C does, then as a cancelled
// job's runner does with SIGTERM. A check run may stay open, for finalize
// to cancel, but must never report success.
func (fx fixture) checkCancelled(t *testing.T, argv []string) {
	t.Helper()

	fake := spec.Fake(t)
	proc, _ := fx.startSlow(t, fake, argv)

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

func (fx fixture) checkKilled(t *testing.T, argv []string) {
	t.Helper()

	fake := spec.Fake(t)
	proc, opts := fx.startSlow(t, fake, argv)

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

// hasPipefail says whether shell has set -o pipefail, which the tee
// check needs.
func hasPipefail(shell []string) bool {
	return exec.Command(shell[0], append(shell[1:], "-c", "set -o pipefail")...).Run() == nil
}

// TestIntegrationMethodsFromAShellScript makes a check with each method
// from a POSIX shell script, in each shell, each check in a subshell of
// its own, as docs/tools/bash.md shows for bash.
func TestIntegrationMethodsFromAShellScript(t *testing.T) {
	t.Parallel()

	for _, shell := range [][]string{{"bash"}, {"bash", "--posix"}, {"busybox", "sh"}, {"dash"}} {
		t.Run(strings.Join(shell, " "), func(t *testing.T) {
			t.Parallel()

			if runtime.GOOS != "linux" && shell[0] != "bash" {
				t.Skip("plain sh scripts are tested on Linux only")
			}

			spec.Require(t, shell[0])

			checks := []string{"style", "fifo", "eval"}
			if hasPipefail(shell) {
				checks = []string{"style", "tee", "fifo", "eval"}
			}

			script := func(names ...string) []string {
				return append(append(slices.Clone(shell), "./checks.sh"), names...)
			}

			runFixture(t, fixture{
				requires: shell[:1],
				dir:      "shell",
				all:      script(checks...),
				checks:   checks,
				session:  func(name string) []string { return script(name) },
				sessions: checks[1:],
			})
		})
	}
}
