package spec_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestGoTaskExample(t *testing.T) {
	t.Parallel()

	runToolExample(t, toolExample{
		requires:    []string{"task"},
		example:     "go-task",
		all:         []string{"task", "validate"},
		checks:      exampleChecks(),
		failTool:    "sphinx-build",
		failChecks:  docsChecks(),
		session:     []string{"task", "docs-fifo"},
		sessionName: "docs-fifo",
		sessionTool: "uv",
	})
}

// deferredEndTaskfile brackets a task's commands with begin and an end
// under defer, as docs/usage.md shows for go-task, so end gets the exit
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
