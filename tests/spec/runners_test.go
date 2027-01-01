package spec_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// What checkmuxer relies on from each task runner and from a program
// driving it, with a fixture in tests/spec/testdata/ that makes a check
// with each method the runner can use, run when the runner is installed.

func TestIntegrationMethodsUnderGoTask(t *testing.T) {
	t.Parallel()

	runFixture(t, fixture{
		requires: []string{"task"},
		dir:      "go-task",
		all:      []string{"task", "validate"},
		checks:   []string{"style", "tee", "fifo", "eval"},
		session:  func(name string) []string { return []string{"task", name} },
		sessions: []string{"tee", "fifo", "eval"},
	})
}

func TestIntegrationMethodsUnderMake(t *testing.T) {
	t.Parallel()

	runFixture(t, fixture{
		requires: []string{"make", "bash"},
		dir:      "make",
		all:      []string{"make", "-s", "validate"},
		checks:   []string{"style", "tee", "fifo", "eval"},
		session:  func(name string) []string { return []string{"make", "-s", name} },
		sessions: []string{"tee", "fifo", "eval"},
	})
}

// supportedShell is env, which outside Linux also names bash as the shell a
// runner uses, as sh there can be a bash older than checkmuxer supports.
func supportedShell(name, value string, env ...string) []string {
	if runtime.GOOS != "linux" {
		env = append(env, name, value)
	}

	return env
}

func miseEnv(dir string) []string {
	return supportedShell("MISE_UNIX_DEFAULT_INLINE_SHELL_ARGS", "bash -c -o errexit",
		"MISE_TRUSTED_CONFIG_PATHS", dir, "MISE_YES", "1")
}

// mise runs validate's tasks in parallel with their output prefixed, and
// names the running task in MISE_TASK_NAME, which the fixture passes to run.
func TestIntegrationMethodsUnderMise(t *testing.T) {
	t.Parallel()

	runFixture(t, fixture{
		requires: []string{"mise", "bash"},
		dir:      "mise",
		env:      miseEnv,
		all:      []string{"mise", "run", "--continue-on-error", "validate"},
		checks:   []string{"style", "tee", "fifo", "eval"},
		session:  func(name string) []string { return []string{"mise", "run", name} },
		sessions: []string{"tee", "fifo", "eval"},
	})
}

// mise sends SIGTERM to the tasks still running when one fails, which
// their traps turn into exit code 143: each is cancelled, or left open for
// finalize when mise stops it before its end is done.
func TestMiseStoppingTasksCancelsTheirChecks(t *testing.T) {
	t.Parallel()
	spec.Require(t, "mise", "bash")

	// The tasks still running when style fails, each in its slow build.
	stopped := []string{"tee", "fifo", "eval"}

	fake := spec.Fake(t)
	dir := spec.Fixture(t, "mise")
	env := spec.ActionsEnv(t, fake).With(miseEnv(dir)...).With(spec.Fail("lint")...).With(spec.Slow(failTool)...).
		With(spec.WaitForSlow(t.TempDir(), len(stopped), "lint")...)

	res := spec.Run(t, spec.Options{Env: env, Dir: dir, Path: []string{spec.FakeTools()}}, "mise", "run", "validate")
	if res.TimedOut || res.ExitCode == 0 {
		t.Fatalf("mise = %+v, want it to stop the other tasks and fail", res)
	}

	if run := checkRunNamed(t, fake, "style"); run.Conclusion != "failure" {
		t.Errorf("style = %+v, want failure", run)
	}

	runs := byName(t, fake)
	for _, name := range stopped {
		run, ok := runs[name]
		if !ok {
			t.Errorf("no check run %q, want one for each task mise stopped", name)
			continue
		}

		if run.Status == "completed" && run.Conclusion != "cancelled" {
			t.Errorf("check run %q completed as %s after mise stopped it, want cancelled or left open", name, run.Conclusion)
		}
	}
}

// npm runs a script with sh -c, and names the running script in
// npm_lifecycle_event, which the fixture passes to run, also around an npm
// run of another script.
func TestIntegrationMethodsUnderNpm(t *testing.T) {
	t.Parallel()

	runFixture(t, fixture{
		requires: []string{"npm", "node"},
		dir:      "npm",
		env: func(string) []string {
			return supportedShell("npm_config_script_shell", "bash", "npm_config_update_notifier", "false")
		},
		all:      []string{"npm", "run", "-s", "validate"},
		checks:   []string{"style", "several", "eval"},
		session:  func(name string) []string { return []string{"npm", "run", "-s", name} },
		sessions: []string{"eval"},
	})
}

func TestIntegrationMethodsFromPython(t *testing.T) {
	t.Parallel()

	runFixture(t, fixture{
		requires: []string{"python3"},
		dir:      "python",
		all:      []string{"python3", "checks.py"},
		checks:   []string{"style", "tee", "fifo", "eval"},
		session:  func(name string) []string { return []string{"python3", "checks.py", name} },
		sessions: []string{"tee", "fifo", "eval"},
	})
}

// deferredEndTaskfile brackets a task's commands with begin and an end
// under defer, as docs/tools/go-task.md shows, so end gets the exit
// code of the command that failed, or of the interrupt.
const deferredEndTaskfile = `version: '3'
set: [errexit, nounset, pipefail]
tasks:
  check:
    cmds:
      - checkmuxer begin {{shellQuote .TASK}}
      - defer: checkmuxer end {{shellQuote .TASK}} {{.EXIT_CODE | default 0}}
      - echo first 2>&1 | checkmuxer tee {{shellQuote .TASK}}
      - sh -c "$FIRST" 2>&1 | checkmuxer tee {{shellQuote .TASK}}
      - echo last 2>&1 | checkmuxer tee {{shellQuote .TASK}}
`

func startDeferredEnd(t *testing.T, fake *githubfake.Server, first string) (*spec.Process, string) {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Taskfile.yml"), []byte(deferredEndTaskfile), 0o600); err != nil {
		t.Fatal(err)
	}

	env := spec.ActionsEnv(t, fake).With("FIRST", first)

	return spec.Start(t, spec.Options{Env: env, Dir: dir}, "task", "check"), dir
}

func TestGoTaskDeferredEndReportsTheExitCode(t *testing.T) {
	t.Parallel()
	spec.Require(t, "task")

	for _, tt := range []struct {
		name, first, conclusion, summary string
		last                             bool
	}{
		{"every command passes", "true", "success", "Exit code 0 ", true},
		{"a command fails", "exit 3", "failure", "Exit code 3 ", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			proc, _ := startDeferredEnd(t, fake, tt.first)
			res := proc.Wait()

			if (res.ExitCode == 0) != (tt.conclusion == "success") {
				t.Errorf("task exited %d, want it to say whether a command failed: %+v", res.ExitCode, res)
			}

			run := onlyCheckRun(t, fake)
			if run.Status != "completed" || run.Conclusion != tt.conclusion || !strings.HasPrefix(run.Output.Summary, tt.summary) {
				t.Errorf("check run = %+v, want %s with a summary starting %q", run, tt.conclusion, tt.summary)
			}

			if strings.Contains(run.Output.Text, "last") != tt.last || !strings.Contains(run.Output.Text, "first") {
				t.Errorf("output text = %q, want first, and last only if nothing failed before it", run.Output.Text)
			}
		})
	}
}

func TestGoTaskDeferredEndCancelsOnInterrupt(t *testing.T) {
	t.Parallel()
	spec.Require(t, "task")

	fake := spec.Fake(t)
	// The shell makes started itself and then execs sleep, so the SIGINT
	// can't land while it waits on a child such as touch: a shell that
	// sees its child exit normally takes it that the child handled the
	// SIGINT, drops it, and runs the next command.
	proc, dir := startDeferredEnd(t, fake, ": > started; exec sleep 30")
	spec.WaitForFile(t, filepath.Join(dir, "started"))

	if err := proc.SignalGroup(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	if res := proc.Wait(); res.TimedOut || res.ExitCode == 0 {
		t.Fatalf("task = %+v, want it interrupted", res)
	}

	run := onlyCheckRun(t, fake)
	if run.Status != "completed" || run.Conclusion != "cancelled" || !strings.HasPrefix(run.Output.Summary, "Exit code 130 ") {
		t.Errorf("check run = %+v, want it cancelled by the deferred end, with exit code 130", run)
	}
}
