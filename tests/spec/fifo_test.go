package spec_test

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestFIFOsCaptureBothStreamsAndKeepThemApart(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin --fifo docs
		IO_OUT="$(checkmuxer fifo docs stdout)"
		IO_ERR="$(checkmuxer fifo docs stderr)"
		{ echo built; echo "a warning" >&2; } >"$IO_OUT" 2>"$IO_ERR"
		sleep 1
		sh -c 'echo build failed >&2; exit 4' >"$IO_OUT" 2>"$IO_ERR"
		checkmuxer end docs $?
	`)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if !strings.Contains(res.Stdout, "built\n") || strings.Contains(res.Stdout, "warning") {
		t.Errorf("stdout = %q, want only the commands' stdout", res.Stdout)
	}

	if !strings.Contains(res.Stderr, "a warning\n") || !strings.Contains(res.Stderr, "build failed\n") || strings.Contains(res.Stderr, "built") {
		t.Errorf("stderr = %q, want only the commands' stderr", res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || run.Updates != 1 || !strings.Contains(run.Output.Summary, "Exit code 4") {
		t.Errorf("check run = %+v, want failure from exit code 4", run)
	}

	for _, want := range []string{"built", "a warning", "build failed"} {
		if !strings.Contains(run.Output.Text, want) {
			t.Errorf("output text = %q, want %q", run.Output.Text, want)
		}
	}
}

func TestBeginFIFOEvalRedirectsTheRestOfAScript(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -eu
		eval "$(checkmuxer begin --fifo --eval pulumi-version)"
		cli_version=3.1
		echo "cli $cli_version"
		echo "sdk 3.2" >&2
		[ "$cli_version" = 3.2 ]
	`)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want the script's own 1", res.ExitCode)
	}

	if !strings.Contains(res.Stdout+res.Stderr, "cli 3.1") || !strings.Contains(res.Stdout+res.Stderr, "sdk 3.2") {
		t.Errorf("job log = %q + %q, want the script's output", res.Stdout, res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || !strings.Contains(run.Output.Text, "cli 3.1") || !strings.Contains(run.Output.Text, "sdk 3.2") {
		t.Errorf("check run = %+v", run)
	}
}

func TestFIFOOutputAtEndHoldsNoPipe(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		variable []string
		flag     string
	}{
		"with --job-log at-end":   {nil, "--job-log at-end"},
		"with CHECKMUXER_JOB_LOG": {[]string{"CHECKMUXER_JOB_LOG", "at-end"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(tt.variable...)

			res := spec.Shell(t, spec.Options{Env: env}, fmt.Sprintf(`
				checkmuxer begin --fifo %s docs | cat
				echo "begin returned"
				echo built >"$(checkmuxer fifo docs stdout)"
				checkmuxer end docs 0
			`, tt.flag))

			if res.TimedOut {
				t.Fatalf("timed out, so something held begin's output: %+v", res)
			}

			if !strings.Contains(res.Stdout, "begin returned\nbuilt\n") {
				t.Errorf("stdout = %q, want end to print the output after begin returned", res.Stdout)
			}

			if run := onlyCheckRun(t, fake); run.Conclusion != "success" || !strings.Contains(run.Output.Text, "built") {
				t.Errorf("check run = %+v", run)
			}
		})
	}
}

func TestFIFOsOutsideActionsGoStraightThrough(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", "")

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -eu
		checkmuxer fifo lint stdout
		checkmuxer fifo lint stderr
		printf 'eval:[%s]\n' "$(checkmuxer begin --fifo --eval lint)"
		checkmuxer begin --fifo lint
		echo out >"$(checkmuxer fifo lint stdout)"
		echo err 2>"$(checkmuxer fifo lint stderr)" >&2
		checkmuxer end lint 0
	`)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if want := "/dev/stdout\n/dev/stderr\neval:[]\nout\n"; res.Stdout != want || res.Stderr != "err\n" {
		t.Errorf("result = %+v, want stdout %q and stderr %q", res, want, "err\n")
	}

	if len(fake.Requests()) != 0 || len(spec.StateFiles(t, env)) != 0 {
		t.Error("API requests or state outside Actions")
	}
}

func TestACollectorWithoutEndStopsByItself(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin --fifo --job-log at-end abandoned
		echo "last words" >"$(checkmuxer fifo abandoned stdout)"
	`)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	deadline := time.Now().Add(10 * time.Second)

	for {
		records, _ := spec.Journal(t, env)

		stopped := false
		for _, r := range records {
			stopped = stopped || r.Event == state.EventCollectorStopped
		}

		if stopped {
			break
		}

		if time.Now().After(deadline) {
			t.Fatal("the collector was still running 10s after its shell exited")
		}

		time.Sleep(100 * time.Millisecond)
	}

	if files := spec.StateFiles(t, env); !containsFileWith(files, "last words") {
		t.Error("the collector didn't keep the output written before its shell exited")
	}
}

func containsFileWith(files []string, text string) bool {
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil && strings.Contains(string(data), text) {
			return true
		}
	}

	return false
}

func TestManyTerminalsWithFIFOsAtOnce(t *testing.T) {
	t.Parallel()

	const shells = 8

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	var wg sync.WaitGroup

	for i := range shells {
		wg.Go(func() {
			res := spec.Shell(t, spec.Options{Env: env}, fmt.Sprintf(`
				checkmuxer begin --fifo same
				for n in 1 2 3; do echo "shell-%[1]d out $n"; echo "shell-%[1]d err $n" >&2; done \
					>"$(checkmuxer fifo same stdout)" 2>"$(checkmuxer fifo same stderr)"
				checkmuxer end same %[2]d
			`, i, i%2))
			if res.TimedOut {
				t.Errorf("shell %d timed out: %+v", i, res)
			}
		})
	}

	wg.Wait()

	runs := fake.CheckRuns()
	if len(runs) != shells {
		t.Fatalf("check runs = %d, want %d", len(runs), shells)
	}

	shellOf := regexp.MustCompile(`shell-(\d+) (?:out|err) \d`)

	for _, run := range runs {
		owners := map[string]bool{}
		for _, m := range shellOf.FindAllStringSubmatch(run.Output.Text, -1) {
			owners[m[1]] = true
		}

		if len(owners) != 1 || len(shellOf.FindAllString(run.Output.Text, -1)) != 6 {
			t.Errorf("check run %d holds output of shells %v: %q", run.ID, owners, run.Output.Text)
		}

		if run.Status != "completed" || run.Updates != 1 {
			t.Errorf("check run %d: %s after %d updates", run.ID, run.Status, run.Updates)
		}
	}
}

func TestEndSaysWhatTheCollectorCouldntEcho(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The collector echoes to begin's stdout, a pipe whose reader has
	// exited by the time the output comes.
	res := spec.Run(t, spec.Options{Env: env}, "bash", "-c", `
		checkmuxer begin --fifo --job-log live docs | true
		echo kept >"$(checkmuxer fifo docs stdout)"
		checkmuxer end docs 0
	`)

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	if !strings.Contains(res.Stderr, "the collector couldn't keep or echo all the output") {
		t.Errorf("stderr = %q, want end to say the collector couldn't echo", res.Stderr)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" || !strings.Contains(run.Output.Text, "kept") {
		t.Errorf("check run = %+v, want success with the output kept", run)
	}
}

// endFirst is the command the refusal gives to end the open check sooner.
const endFirst = `rc=$?; trap - EXIT; { true >&3; } 2>/dev/null && exec >&3 2>&4 3>&- 4>&-; checkmuxer end first "$rc"`

func TestEndingTheOpenCheckAsTheRefusalSaysKeepsItsResult(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)

	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, `
		eval "$(checkmuxer begin --fifo --eval first)"
		false
	`+endFirst)

	if res.TimedOut || res.ExitCode != 0 || strings.Contains(res.Stderr, "Bad file descriptor") {
		t.Fatalf("result = %+v", res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v, want failure from the command before", run)
	}
}

func TestASecondBeginEvalInAShellIsRefused(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The redirect makes bash fork once more for $(...), which only Linux
	// tells from a subshell.
	redirect := ""
	if runtime.GOOS == "linux" {
		redirect = " 2>/dev/null"
	}

	// A begin and end without --eval don't end the shell's part.
	res := spec.Shell(t, spec.Options{Env: env}, fmt.Sprintf(`
		eval "$(checkmuxer begin --fifo --eval first)"
		export CHECKMUXER_RUN_NAME=first
		(checkmuxer begin; checkmuxer end 0)
		eval "$(checkmuxer begin --fifo --eval second%s)" || echo "second refused"
		echo "still first, name=${CHECKMUXER_RUN_NAME-unset}"
	`, redirect))

	if res.TimedOut {
		t.Fatalf("timed out: %+v", res)
	}

	eval := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, spec.Fake(t))}, `
		set -e
		eval "$(checkmuxer begin --fifo --eval first)"
		eval "$(checkmuxer begin --fifo --eval second)"
		echo "not reached"
	`)

	if eval.ExitCode != 1 || strings.Contains(eval.Stdout, "not reached") {
		t.Errorf("result = %+v, want set -e to stop at the refused begin", eval)
	}

	for _, want := range []string{"::error::", `the check "first" open`, endFirst} {
		if !strings.Contains(eval.Stderr, want) {
			t.Errorf("stderr = %q, want %q", eval.Stderr, want)
		}
	}

	if !strings.Contains(res.Stderr, "second refused\nstill first, name=first\n") {
		t.Errorf("job log = %q, want the script to carry on after the refusal", res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Name != "first" || run.Conclusion != "success" || !strings.Contains(run.Output.Text, "still first") {
		t.Errorf("check run = %+v, want first to succeed with its own output", run)
	}
}

func TestBeginEvalIsAllowedWhereItLeavesTheOpenCheckAlone(t *testing.T) {
	t.Parallel()

	for name, script := range map[string]string{
		"in a subshell":     `( eval "$(checkmuxer begin --fifo --eval second)" )`,
		"in a child script": `bash -c 'eval "$(checkmuxer begin --fifo --eval second)"'`,
		"once the first has ended": endFirst + `
			eval "$(checkmuxer begin --fifo --eval second)"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake)

			res := spec.Shell(t, spec.Options{Env: env}, "set -e\n"+
				`eval "$(checkmuxer begin --fifo --eval first)"`+"\n"+script)

			if res.TimedOut || res.ExitCode != 0 {
				t.Fatalf("result = %+v", res)
			}

			runs := fake.CheckRuns()
			if len(runs) != 2 || runs[0].Conclusion != "success" || runs[1].Conclusion != "success" {
				t.Errorf("check runs = %+v, want two successes", runs)
			}
		})
	}
}

func TestAShellThatEndedItsPartOfASharedCheckMayBeginAnother(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The script's stdout is a pipe, as in most CI steps, which end shares
	// with the shell and whatever started it. A subshell keeps the first
	// check open meanwhile.
	res := spec.Shell(t, spec.Options{Env: env}, fmt.Sprintf(`
		set -e
		cd %q
		eval "$(checkmuxer begin --fifo --eval first)"
		(
			eval "$(checkmuxer begin --fifo --eval first)"
			touch joined
			while [ ! -e done ]; do sleep 0.1; done
		) &
		while [ ! -e joined ]; do sleep 0.1; done
		exec >&3 2>&4 3>&- 4>&-
		checkmuxer end first 0
		eval "$(checkmuxer begin --fifo --eval second)"
		touch done
		wait
	`, t.TempDir()))

	if res.TimedOut || res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}

	runs := fake.CheckRuns()
	if len(runs) != 2 || runs[0].Conclusion != "success" || runs[1].Conclusion != "success" {
		t.Errorf("check runs = %+v, want two successes", runs)
	}
}
