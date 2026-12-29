package spec_test

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestBeginTeeEndMakeOneCheckRun(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -e
		checkmuxer begin docs
		echo first step | checkmuxer tee docs
		echo second step >&2 2>&1 | checkmuxer tee docs
		{ echo third; echo fourth >&2; } 2>&1 | checkmuxer tee docs
		checkmuxer end docs 0
		echo "all exited 0"
	`)

	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "all exited 0") {
		t.Fatalf("result = %+v", res)
	}

	if !strings.Contains(res.Stdout, "first step\n") || !strings.Contains(res.Stdout, "third\nfourth\n") {
		t.Errorf("stdout = %q, want tee to copy its input", res.Stdout)
	}

	run := onlyCheckRun(t, fake)
	if run.Name != "docs" || run.Status != "completed" || run.Conclusion != "success" || run.Updates != 1 {
		t.Errorf("check run = %+v", run)
	}

	for _, want := range []string{"first step", "third", "fourth"} {
		if !strings.Contains(run.Output.Text, want) {
			t.Errorf("output text = %q, want %q", run.Output.Text, want)
		}
	}
}

func TestTeeKeepsTheOutputWhenItsStdoutIsAClosedPipe(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The reader of tee's stdout exits at once, so its writes fail.
	res := spec.Run(t, spec.Options{Env: env}, "bash", "-c", `
		checkmuxer begin docs
		{ sleep 0.5; echo kept; } | checkmuxer tee docs | true
		echo "tee=${PIPESTATUS[1]}" >&2
		checkmuxer end docs 0
	`)

	if !strings.Contains(res.Stderr, "tee=0\n") || !strings.Contains(res.Stderr, "didn't reach the job log") {
		t.Fatalf("stderr = %q, want tee to warn and exit 0", res.Stderr)
	}

	if run := onlyCheckRun(t, fake); run.Status != "completed" || !strings.Contains(run.Output.Text, "kept") {
		t.Errorf("check run = %+v", run)
	}
}

func TestBeginEvalFinishesWhenItsStdoutIsAClosedPipe(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The reader of begin's stdout has exited before begin writes to it.
	res := spec.Run(t, spec.Options{Env: env}, "bash", "-c", `
		{ sleep 0.5; checkmuxer begin --fifo --eval docs; } | true
		echo "begin=${PIPESTATUS[0]}" >&2
		checkmuxer end docs 0
	`)

	if !strings.Contains(res.Stderr, "begin=0\n") || !strings.Contains(res.Stderr, "could not print the shell code for --eval") {
		t.Fatalf("stderr = %q, want begin to warn and exit 0", res.Stderr)
	}

	if run := onlyCheckRun(t, fake); run.Status != "completed" || run.Conclusion != "success" {
		t.Errorf("check run = %+v", run)
	}
}

func TestEndConcludesFromItsExitCode(t *testing.T) {
	t.Parallel()

	tests := map[string]string{"3": "failure", "130": "cancelled", "143": "cancelled", "oops": "failure"}
	for code, want := range tests {
		t.Run(code, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake)

			res := spec.Shell(t, spec.Options{Env: env},
				fmt.Sprintf("checkmuxer begin c && checkmuxer end c %s && echo end exited 0", code))

			if !strings.Contains(res.Stdout, "end exited 0") {
				t.Errorf("result = %+v, want begin and end to exit 0", res)
			}

			if run := onlyCheckRun(t, fake); run.Conclusion != want {
				t.Errorf("conclusion = %q, want %q", run.Conclusion, want)
			}
		})
	}
}

func TestTheSameCheckInTwoTerminalsMakesTwoCheckRuns(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	dir := t.TempDir()

	script := func(me, other, code string) string {
		return fmt.Sprintf(`
			checkmuxer begin test
			touch %[1]q
			while [ ! -e %[2]q ]; do sleep 0.02; done
			echo "output of %[3]s" | checkmuxer tee test
			checkmuxer end test %[4]s
		`, filepath.Join(dir, me), filepath.Join(dir, other), me, code)
	}

	var wg sync.WaitGroup

	wg.Go(func() { spec.Shell(t, spec.Options{Env: env}, script("a", "b", "0")) })
	wg.Go(func() { spec.Shell(t, spec.Options{Env: env}, script("b", "a", "1")) })
	wg.Wait()

	runs := fake.CheckRuns()
	if len(runs) != 2 {
		t.Fatalf("check runs = %+v, want two", runs)
	}

	for _, run := range runs {
		switch {
		case strings.Contains(run.Output.Text, "output of a"):
			if run.Conclusion != "success" || strings.Contains(run.Output.Text, "output of b") {
				t.Errorf("terminal a's check run = %+v", run)
			}
		case strings.Contains(run.Output.Text, "output of b"):
			if run.Conclusion != "failure" || strings.Contains(run.Output.Text, "output of a") {
				t.Errorf("terminal b's check run = %+v", run)
			}
		default:
			t.Errorf("check run with neither terminal's output: %+v", run)
		}
	}
}

func TestTheSameCheckTwiceInOneShellMakesOneCheckRun(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	spec.Shell(t, spec.Options{Env: env}, `
		checkmuxer begin build
		checkmuxer begin build
		echo one | checkmuxer tee build
		checkmuxer end build 0
		echo two | checkmuxer tee build
		checkmuxer end build 1
	`)

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || run.Updates != 1 {
		t.Errorf("check run = %+v, want one completion, as failure", run)
	}

	if !strings.Contains(run.Output.Text, "one") || !strings.Contains(run.Output.Text, "two") {
		t.Errorf("output text = %q, want both parts' output", run.Output.Text)
	}
}

func TestTheSameCheckManyTimesAtOnceInOneShellMakesOneCheckRun(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	spec.Shell(t, spec.Options{Env: env}, `
		for i in 1 2 3 4 5 6 7 8; do checkmuxer begin build & done
		wait
		for i in 1 2 3 4 5 6 7 8; do
			{ echo "part $i" | checkmuxer tee build; checkmuxer end build $((i == 5)); } &
		done
		wait
	`)

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || run.Updates != 1 || strings.Count(run.Output.Text, "part ") != 8 {
		t.Errorf("check run = %+v, want one completion, as failure, with all 8 parts' output", run)
	}
}

func TestCheckmuxerScopeJoinsSessions(t *testing.T) {
	t.Parallel()

	t.Run("with it, begin and end in different sessions find each other", func(t *testing.T) {
		t.Parallel()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake).With("CHECKMUXER_SCOPE", "deploy")

		spec.Shell(t, spec.Options{Env: env}, "checkmuxer begin deploy")
		spec.Shell(t, spec.Options{Env: env}, "echo shipped | checkmuxer tee deploy; checkmuxer end deploy 0")

		run := onlyCheckRun(t, fake)
		if run.Status != "completed" || run.Conclusion != "success" || !strings.Contains(run.Output.Text, "shipped") {
			t.Errorf("check run = %+v", run)
		}
	})

	t.Run("without it, end says to set it", func(t *testing.T) {
		t.Parallel()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake)

		spec.Shell(t, spec.Options{Env: env}, "checkmuxer begin deploy")
		res := spec.Shell(t, spec.Options{Env: env}, "checkmuxer end deploy 0")

		if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_SCOPE") {
			t.Errorf("result = %+v, want exit 0 and a pointer to CHECKMUXER_SCOPE", res)
		}

		if run := onlyCheckRun(t, fake); run.Status != "in_progress" {
			t.Errorf("status = %q, want in_progress", run.Status)
		}
	})
}

func TestTeeAndEndWithoutBegin(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -e
		echo still copied | checkmuxer tee nothing
		checkmuxer end nothing 0
	`)

	if res.ExitCode != 0 || res.Stdout != "still copied\n" {
		t.Errorf("result = %+v, want exit 0 and tee to copy", res)
	}

	if len(fake.CheckRuns()) != 0 {
		t.Error("a check run was created without begin")
	}
}

func TestSessionsOutsideActionsOnlyCopy(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", "")

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -e
		checkmuxer begin lint
		echo copied | checkmuxer tee lint
		checkmuxer end lint 1
	`)

	if res.ExitCode != 0 || res.Stdout != "copied\n" || res.Stderr != "" {
		t.Errorf("result = %+v, want only tee's copy", res)
	}

	if len(fake.Requests()) != 0 {
		t.Error("API requests were made outside Actions")
	}

	if files := spec.StateFiles(t, env); len(files) != 0 {
		t.Errorf("state files = %v, want none", files)
	}
}

func TestManyTerminalsAtOnceEachGetTheirOwnCheckRun(t *testing.T) {
	t.Parallel()

	const shells = 12

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	var wg sync.WaitGroup

	for i := range shells {
		wg.Go(func() {
			spec.Shell(t, spec.Options{Env: env}, fmt.Sprintf(`
				checkmuxer begin same
				for n in 1 2 3; do echo "shell-%[1]d line $n"; done | checkmuxer tee same
				checkmuxer end same %[2]d
			`, i, i%2))
		})
	}

	wg.Wait()

	runs := fake.CheckRuns()
	if len(runs) != shells {
		t.Fatalf("check runs = %d, want %d", len(runs), shells)
	}

	shellOf := regexp.MustCompile(`shell-(\d+) line`)

	for _, run := range runs {
		owners := map[string]bool{}
		for _, m := range shellOf.FindAllStringSubmatch(run.Output.Text, -1) {
			owners[m[1]] = true
		}

		if len(owners) != 1 || strings.Count(run.Output.Text, " line ") != 3 {
			t.Errorf("check run %d holds output of shells %v: %q", run.ID, owners, run.Output.Text)
			continue
		}

		var i int
		for o := range owners {
			if _, err := fmt.Sscan(o, &i); err != nil {
				t.Fatal(err)
			}
		}

		want := map[int]string{0: "success", 1: "failure"}[i%2]
		if run.Status != "completed" || run.Updates != 1 || run.Conclusion != want {
			t.Errorf("shell %d's check run: %s, %s after %d updates, want %s once", i, run.Status, run.Conclusion, run.Updates, want)
		}
	}

	if _, errs := spec.Journal(t, env); len(errs) != 0 {
		t.Errorf("journal errors: %v", errs)
	}
}

func TestTeeAndFifoWarnOfJournalLinesTheyCantRead(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -e
		checkmuxer begin docs
		for journal in "$CHECKMUXER_STATE_DIR"/*/journal.jsonl; do echo 'not a record' >>"$journal"; done
		echo still copied | checkmuxer tee docs
		checkmuxer fifo docs stdout >/dev/null
	`)

	if res.ExitCode != 0 || res.Stdout != "still copied\n" {
		t.Fatalf("result = %+v, want exit 0 and tee to copy", res)
	}

	if n := strings.Count(res.Stderr, "journal.jsonl line "); n != 2 {
		t.Errorf("stderr = %q, want tee and fifo each to warn of the line they can't read", res.Stderr)
	}
}

func TestEndWarnsOfAJournalLineItCantReadOnce(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
		set -e
		checkmuxer begin --fifo docs
		for journal in "$CHECKMUXER_STATE_DIR"/*/journal.jsonl; do echo 'not a record' >>"$journal"; done
		checkmuxer end docs 0
	`)

	if res.ExitCode != 0 {
		t.Fatalf("result = %+v, want exit 0", res)
	}

	if n := strings.Count(res.Stderr, "journal.jsonl line "); n != 1 {
		t.Errorf("stderr = %q, want end to warn of the line it can't read once", res.Stderr)
	}
}

func TestSessionsMatchWithinANamespace(t *testing.T) {
	t.Parallel()

	t.Run("begin, tee and end in one namespace make one check run", func(t *testing.T) {
		t.Parallel()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAMESPACE", "linux", "CHECKMUXER_COLOR", "never")

		res := spec.Shell(t, spec.Options{Env: env}, `
			checkmuxer begin lint
			echo shipped | checkmuxer tee lint
			checkmuxer end --namespace-separator : lint 0
		`)
		wantExit(t, res, 0)
		wantContains(t, "stderr", res.Stderr, "linux/lint: success")

		run := onlyCheckRun(t, fake)
		if run.Name != "linux/lint" || run.Conclusion != "success" || !strings.Contains(run.Output.Text, "shipped") {
			t.Errorf("check run = %+v", run)
		}
	})

	for _, tt := range []struct{ name, begin, end string }{
		{"another namespace", "--namespace linux", "--namespace macos"},
		{"one without", "--namespace linux", ""},
		{"only end has one", "", "--namespace linux"},
	} {
		t.Run("end in "+tt.name+" finds none and says why", func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake)

			res := spec.Shell(t, spec.Options{Env: env},
				"checkmuxer begin "+tt.begin+" lint; checkmuxer end "+tt.end+" lint 0")
			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "CHECKMUXER_NAMESPACE")

			if run := onlyCheckRun(t, fake); run.Status != "in_progress" {
				t.Errorf("status = %q, want in_progress", run.Status)
			}
		})
	}

	t.Run("begin --eval passes its options on to the end on exit", func(t *testing.T) {
		t.Parallel()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake)

		res := spec.Shell(t, spec.Options{Env: env},
			`eval "$(checkmuxer begin --fifo --eval --namespace linux --namespace-separator : lint)"; echo "in $CHECKMUXER_NAMESPACE"; checkmuxer run --name nested -- true`)
		wantExit(t, res, 0)
		wantCheckRuns(t, fake, "linux:lint", "linux:nested")

		if run := checkRunNamed(t, fake, "linux:lint"); run.Conclusion != "success" || !strings.Contains(run.Output.Text, "in linux") {
			t.Errorf("check run = %+v", run)
		}
	})

	t.Run("a second begin --eval in a shell is refused whatever the namespaces", func(t *testing.T) {
		t.Parallel()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake)

		res := spec.Shell(t, spec.Options{Env: env}, `
			eval "$(checkmuxer begin --fifo --eval --namespace linux lint)"
			eval "$(checkmuxer begin --fifo --eval --namespace macos test)"
		`)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr+fake.CheckRuns()[0].Output.Text, "CHECKMUXER_NAMESPACE=linux")
		wantCheckRuns(t, fake, "linux/lint")
	})
}
