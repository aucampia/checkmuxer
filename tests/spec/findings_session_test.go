package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// inCheck runs script with sh, in a directory with the documents
// one.sarif, none.sarif, two.json and bad, and returns it with the fake.
func inCheck(t *testing.T, script string) (spec.Result, *githubfake.Server) {
	t.Helper()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	put(t, dir, "one.sarif", oneFinding())
	put(t, dir, "none.sarif", sarif())
	put(t, dir, "two.json", `[{"description": "blocks", "check_name": "B", "fingerprint": "1", "severity": "blocker", "location": {"path": "b.py", "lines": {"begin": 2}}}]`)
	put(t, dir, "bad", "boom\n")
	put(t, dir, "long.sarif", longFindings())

	// As written after the check's begin, which the script runs later.
	later := time.Now().Add(time.Hour)
	for _, name := range []string{"one.sarif", "none.sarif", "two.json", "bad", "long.sarif"} {
		if err := os.Chtimes(filepath.Join(dir, name), later, later); err != nil {
			t.Fatal(err)
		}
	}

	return spec.Shell(t, spec.Options{Env: env, Dir: dir}, script), fake
}

func TestFindingsAreReportedByTheOpenCheck(t *testing.T) {
	t.Parallel()

	// The same after each kind of begin, from a pipe or a file.
	for name, script := range map[string]string{
		"begin": `checkmuxer begin lint
			echo out | checkmuxer tee lint
			checkmuxer findings --format sarif lint <one.sarif; echo "findings $?"
			checkmuxer findings --format gitlab --file two.json lint
			checkmuxer end lint 0`,
		"begin --fifo": `checkmuxer begin --fifo lint
			echo out >>"$(checkmuxer fifo lint stdout)"
			cat one.sarif | checkmuxer findings --format sarif lint >>"$(checkmuxer fifo lint stdout)"; echo "findings $?"
			checkmuxer findings --format gitlab --file two.json lint
			checkmuxer end lint 0`,
		"begin --fifo --eval": `eval "$(checkmuxer begin --fifo --eval lint)"
			echo out
			cat one.sarif | checkmuxer findings --format sarif lint; echo "findings $?"
			checkmuxer findings --format gitlab --file two.json lint || true`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, fake := inCheck(t, script)
			wantExit(t, res, 0)

			log := res.Stdout + res.Stderr
			wantContains(t, "job log", log, "findings 1", "lint: 1 finding: 1 failure.", "failure (2 findings)")
			// Neither the document nor the list of its findings.
			wantLacks(t, "job log", log, "demo-lint", "src/a.go")

			run := onlyCheckRun(t, fake)
			if run.Conclusion != "failure" || len(run.Annotations) != 2 ||
				!strings.HasPrefix(run.Output.Summary, "Exit code 0 after ") ||
				!strings.HasSuffix(run.Output.Summary, ". 2 findings: 2 failure.") {
				t.Errorf("check run = %+v", run)
			}

			wantContains(t, "text", run.Output.Text, "src/a.go:3", "b.py:2", "The tail of the output:", "out")
			wantLacks(t, "text", run.Output.Text, "demo-lint")
		})
	}
}

func TestACommandThatFailsDecidesBeforeTheFindings(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		script, conclusion, detail string
	}{
		"a command failing before": {`checkmuxer begin lint
			checkmuxer findings --format sarif --file one.sarif lint
			checkmuxer end lint 3`, "failure", "failure (exit code 3)"},
		"a script stopped by the findings": {`bash -c 'set -e
			eval "$(checkmuxer begin --fifo --eval lint)"
			checkmuxer findings --format sarif --file one.sarif lint
			echo after'`, "failure", "failure (exit code 1)"},
		"a command failing after": {`bash -c 'eval "$(checkmuxer begin --fifo --eval lint)"
			checkmuxer findings --format sarif --file one.sarif lint
			exit 3'`, "failure", "failure (exit code 3)"},
		"a cancelled check": {`checkmuxer begin lint
			checkmuxer findings --format sarif --file one.sarif lint
			checkmuxer end lint 143`, "cancelled", "cancelled (exit code 143)"},
		"no findings": {`checkmuxer begin lint
			checkmuxer findings --format sarif --file none.sarif lint
			checkmuxer end lint 0`, "success", "success"},
		"a document that can't be read": {`checkmuxer begin lint
			checkmuxer findings --format sarif lint <bad
			checkmuxer end lint 0`, "failure", "failure (unreadable findings)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, fake := inCheck(t, tt.script)
			wantContains(t, "job log", res.Stdout+res.Stderr, tt.detail)
			wantLacks(t, "job log", res.Stdout+res.Stderr, "after\n")

			run := onlyCheckRun(t, fake)
			if run.Conclusion != tt.conclusion {
				t.Errorf("check run = %+v, want %s", run, tt.conclusion)
			}
		})
	}
}

func TestADocumentThatCantBeReadBesideOneThatCan(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer findings --format sarif lint <bad
		checkmuxer findings --format sarif --file one.sarif lint
		checkmuxer findings --format sarif --file none lint
		checkmuxer end lint 0`)
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "lint: stdin isn't sarif")
	wantLacks(t, "stdout", res.Stdout, "boom")

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || len(run.Annotations) != 1 {
		t.Errorf("check run = %+v", run)
	}

	wantContains(t, "summary", run.Output.Summary, "1 finding: 1 failure.", "Stdin isn't sarif", "The findings file none isn't sarif: it doesn't exist.")
	wantContains(t, "text", run.Output.Text, "src/a.go:3", "The tail of stdin:", "boom")
}

func TestLongFindingsInACheckFitGitHub(t *testing.T) {
	t.Parallel()

	_, fake := inCheck(t, `checkmuxer begin lint
		seq 1 20000 | checkmuxer tee lint >/dev/null
		checkmuxer findings --format sarif --file long.sarif lint
		yes boom | head -20000 | checkmuxer findings --format sarif lint
		checkmuxer end lint 0`)

	run := onlyCheckRun(t, fake)
	if n := utf8.RuneCountInString(run.Output.Text); run.Status != "completed" || n > githubTextLimit {
		t.Errorf("status = %s, text is %d characters", run.Status, n)
	}

	wantContains(t, "text", run.Output.Text, "`E0`", " more\n", "The tail of stdin:", "boom", "The tail of the output:", "20000")
}

func TestFindingsAFileOlderThanTheBeginCountsAsNotWritten(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	put(t, dir, "old.sarif", sarif())

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "old.sarif"), old, old); err != nil {
		t.Fatal(err)
	}

	res := spec.Shell(t, spec.Options{Env: env, Dir: dir}, `checkmuxer begin lint
		checkmuxer findings --format sarif --file old.sarif lint; echo "findings $?"
		checkmuxer end lint 0`)
	wantContains(t, "stdout", res.Stdout, "findings 1")

	run := onlyCheckRun(t, fake)
	wantContains(t, "summary", run.Output.Summary, "older than the check's begin")
}

func TestFindingsTakePathsFromTheDirectoryTheyRanInAndUploadAtOnce(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		mkdir sub
		cd sub
		checkmuxer findings --format sarif --code-scanning lint <../one.sarif
		cd ..
		checkmuxer end lint 0`)
	wantExit(t, res, 0)

	run := onlyCheckRun(t, fake)
	if len(run.Annotations) != 1 || run.Annotations[0].Path != "sub/src/a.go" {
		t.Errorf("annotations = %+v", run.Annotations)
	}

	if ups := fake.SARIFUploads(); len(ups) != 1 || !strings.Contains(string(ups[0].SARIF), `"lint/"`) {
		t.Errorf("uploads = %+v", ups)
	}
}

func TestFindingsAfterEndMakeACheckRunOfTheirOwn(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer end lint 0
		checkmuxer findings --format sarif --file one.sarif lint`)
	wantExit(t, res, 1)

	runs := fake.CheckRuns()
	if len(runs) != 2 || runs[0].Conclusion != "success" || runs[1].Conclusion != "failure" {
		t.Errorf("check runs = %+v", runs)
	}
}

func TestFindingsInAParallelBeginsCheck(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint &
		until grep -qs '"event":"opened"' "$CHECKMUXER_STATE_DIR"/*/journal.jsonl; do sleep 0.05; done
		checkmuxer findings --format sarif --file one.sarif lint
		checkmuxer end lint 0
		wait`)
	wantExit(t, res, 0)

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" || len(run.Annotations) != 1 {
		t.Errorf("check run = %+v", run)
	}
}

func TestFinalizeReadsNoDocuments(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		echo out | checkmuxer tee lint
		checkmuxer findings --format sarif --file one.sarif lint
		checkmuxer finalize`)
	wantExit(t, res, 0)

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "cancelled" || len(run.Annotations) != 0 {
		t.Errorf("check run = %+v", run)
	}

	wantLacks(t, "text", run.Output.Text, "src/a.go")
}

func TestFindingsInACheckWhoseCheckRunCouldntBeCreated(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(refuseCheckRuns(nil))

	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: oneFinding()}, `checkmuxer begin lint
		checkmuxer findings --format sarif lint; echo "findings $?"
		checkmuxer end lint 0`)
	wantContains(t, "stdout", res.Stdout, "findings 1")
	wantContains(t, "stderr", res.Stderr, "the findings aren't reported", "src/a.go:3")
}

func TestFindingsThatCantBeKeptExitByThem(t *testing.T) {
	t.Parallel()

	// A file where the session's directory goes.
	res, _ := inCheck(t, `checkmuxer begin lint
		rm -r "$CHECKMUXER_STATE_DIR"/*/sessions
		touch "$(echo "$CHECKMUXER_STATE_DIR"/*)/sessions"
		checkmuxer findings --format sarif --file one.sarif lint; echo "findings $?"`)
	wantContains(t, "stdout", res.Stdout, "findings 1")
	wantContains(t, "stderr", res.Stderr, "could not keep the document", "src/a.go:3")
}

func TestFindingsCanBeAddedAtTheSameTime(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		for i in 1 2 3 4 5; do checkmuxer findings --format sarif --file one.sarif lint & done
		wait
		checkmuxer end lint 0`)
	wantExit(t, res, 0)

	wantContains(t, "summary", onlyCheckRun(t, fake).Output.Summary, "5 findings: 5 failure.")
}

func TestFindingsStoppedByASignalAddNothing(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		mkfifo pipe
		checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		cat one.sarif >&5
		kill -TERM $!
		wait $!; echo "findings $?"
		exec 5>&-
		checkmuxer end lint 0`)
	wantContains(t, "stdout", res.Stdout, "findings 143")

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" || len(run.Annotations) != 0 {
		t.Errorf("check run = %+v", run)
	}
}

func TestAnUnreadableDocumentLeavesRoomForAShortList(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer findings --format sarif --file one.sarif lint
		printf '%040000d' 0 | checkmuxer findings --format sarif lint
		checkmuxer end lint 0`)
	wantExit(t, res, 0)

	wantContains(t, "text", onlyCheckRun(t, fake).Output.Text, "src/a.go:3", "The tail of stdin")
}

func TestFindingsWhileTheCheckRunIsStillBeingCreated(t *testing.T) {
	t.Parallel()

	// Without its record, the check run looks as if begin were still creating it.
	res, fake := inCheck(t, `checkmuxer begin lint
		sed -i.bak '/"created"/d' "$CHECKMUXER_STATE_DIR"/*/journal.jsonl
		GITHUB_REF=refs/heads/main checkmuxer findings --format sarif --code-scanning --file one.sarif lint; echo "findings $?"`)
	wantContains(t, "stdout", res.Stdout, "findings 1")
	wantContains(t, "stderr", res.Stderr, "isn't created yet", "src/a.go:3", "uploaded the SARIF")

	if n := len(fake.SARIFUploads()); n != 1 {
		t.Errorf("uploads = %d", n)
	}
}

func TestFindingsAreListedWhenTheCheckRunCantBeCompleted(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPatch, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})

	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: oneFinding()}, `checkmuxer begin lint
		checkmuxer findings --format sarif lint
		checkmuxer end lint 0`)
	wantContains(t, "stderr", res.Stderr, "could not complete the check run", "src/a.go:3")
}

func TestRunPrintsTheDocumentWhenTheCheckRunCantBeCompleted(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct{ doc, stream, want string }{
		"findings":   {doc: oneFinding(), stream: "stderr", want: "src/a.go:3"},
		"unreadable": {doc: "not a document", stream: "stdout", want: "not a document"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			fake.Fail(githubfake.Failure{Method: http.MethodPatch, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})

			res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: tt.doc},
				"run", "--findings-format", "sarif", "--name", "lint", "--", "cat")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "could not complete the check run")
			wantContains(t, tt.stream, map[string]string{"stdout": res.Stdout, "stderr": res.Stderr}[tt.stream], tt.want)
		})
	}
}

func TestAnUnreadableDocumentAloneIsNotCountedAsNoFindings(t *testing.T) {
	t.Parallel()

	_, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer findings --format sarif lint <bad
		checkmuxer end lint 0`)

	summary := onlyCheckRun(t, fake).Output.Summary
	wantContains(t, "summary", summary, "Stdin isn't sarif")
	wantLacks(t, "summary", summary, "No findings")
}

func TestFindingsAfterARefusedBeginMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `bash -c 'eval "$(checkmuxer begin --fifo --eval lint)"
		eval "$(checkmuxer begin --fifo --eval other)"
		checkmuxer findings --format sarif --file one.sarif other
		echo "findings $?"'`)
	wantContains(t, "job log", res.Stdout+res.Stderr, "findings 1", "was refused", "src/a.go:3")

	if run := onlyCheckRun(t, fake); run.Name != "lint" {
		t.Errorf("check run = %+v, want only lint's", run)
	}
}

func TestABeginAfterARefusedOneTakesFindings(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `bash -c 'eval "$(checkmuxer begin --fifo --eval lint)"
		eval "$(checkmuxer begin --fifo --eval other)"'
		checkmuxer begin other
		checkmuxer findings --format sarif --file one.sarif other
		checkmuxer end other 0`)
	wantExit(t, res, 0)

	runs := fake.CheckRuns()
	if len(runs) != 2 || runs[1].Name != "other" || runs[1].Conclusion != "failure" || len(runs[1].Annotations) != 1 {
		t.Errorf("check runs = %+v", runs)
	}
}

func TestAnOpenCheckTakesFindingsFromACommandWithoutAToken(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		GITHUB_TOKEN= CHECKMUXER_APP_CLIENT_ID=Iv1 CHECKMUXER_APP_PRIVATE_KEY=none \
			checkmuxer findings --format sarif --file one.sarif lint
		checkmuxer end lint 0`)
	wantContains(t, "stderr", res.Stderr, "no token")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" || len(run.Annotations) != 1 {
		t.Errorf("check run = %+v", run)
	}
}

func TestAnUnreadableDocumentAloneSaysSoInItsResult(t *testing.T) {
	t.Parallel()

	res, _ := inCheck(t, `checkmuxer findings --format sarif lint <bad`)
	wantContains(t, "job log", res.Stdout+res.Stderr, "failure (unreadable findings)")
}

func TestFindingsThatOutliveTheirCheckMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		mkfifo pipe
		checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		sleep 1
		checkmuxer end lint 1
		cat none.sarif >&5
		exec 5>&-
		wait $!; echo "findings $?"`)
	wantContains(t, "stderr", res.Stderr, "no check run is made")
	wantContains(t, "stdout", res.Stdout, "findings 0")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v", run)
	}
}

func TestAStreamThatCantBeReportedReachesTheJobLog(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(refuseCheckRuns(nil))

	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: "fatal: config error\n"}, findingsArgs()...)
	wantExit(t, res, 1)
	wantContains(t, "stdout", res.Stdout, "fatal: config error")
}

func TestFindingsThatOutliveACheckOfAnotherScopeMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `CHECKMUXER_SCOPE=a checkmuxer begin lint
		mkfifo pipe
		CHECKMUXER_SCOPE=b checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		sleep 1
		CHECKMUXER_SCOPE=a checkmuxer end lint 1
		cat none.sarif >&5
		exec 5>&-
		wait $!`)
	wantContains(t, "stderr", res.Stderr, "in another")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v", run)
	}
}

func TestAStreamInACheckThatCantBeCompletedReachesTheJobLog(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPatch, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})

	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: "fatal: config error\n"}, `checkmuxer begin lint
		checkmuxer findings --format sarif lint
		checkmuxer end lint 0`)
	wantContains(t, "stdout", res.Stdout, "fatal: config error")
}

func TestManyUnreadableDocumentsAreCounted(t *testing.T) {
	t.Parallel()

	_, fake := inCheck(t, `checkmuxer begin lint
		for i in $(seq 25); do checkmuxer findings --format sarif --file "missing$i" lint; done
		checkmuxer end lint 0`)

	summary := onlyCheckRun(t, fake).Output.Summary
	wantContains(t, "summary", summary, "5 more can't be read.")

	if n := strings.Count(summary, "doesn't exist"); n != 20 {
		t.Errorf("named = %d, want 20", n)
	}
}

func TestNoDocumentAtAllShowsNoOutput(t *testing.T) {
	t.Parallel()

	_, fake := inCheck(t, `: | checkmuxer findings --format sarif lint`)

	if text := onlyCheckRun(t, fake).Output.Text; text != "" {
		t.Errorf("text = %q", text)
	}
}

func TestFindingsAreListedByAnEndWithoutAToken(t *testing.T) {
	t.Parallel()

	res, _ := inCheck(t, `checkmuxer begin lint
		checkmuxer findings --format sarif --file one.sarif lint
		echo --- >&2
		GITHUB_TOKEN= CHECKMUXER_APP_CLIENT_ID=Iv1 CHECKMUXER_APP_PRIVATE_KEY=none checkmuxer end lint 0`)

	_, after, _ := strings.Cut(res.Stderr, "---")
	wantContains(t, "end's stderr", after, "src/a.go:3")
}

func TestFindingsThatRunPastAWholeCheckMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `mkfifo pipe
		checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		sleep 1
		checkmuxer begin lint
		checkmuxer end lint 1
		cat none.sarif >&5
		exec 5>&-
		wait $!`)
	wantContains(t, "stderr", res.Stderr, "no check run is made")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v", run)
	}
}

func TestFindingsWhileEndStillCompletesMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	// Without its record, the check run looks as if end were still completing it.
	res, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer end lint 1
		sed -i.bak '/"completed"/d' "$CHECKMUXER_STATE_DIR"/*/journal.jsonl
		checkmuxer findings --format sarif --file none.sarif lint`)
	wantContains(t, "stderr", res.Stderr, "no check run is made")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v", run)
	}
}

func TestFindingsStartedWhileEndCompletesMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	// The completed record is held back until findings is reading.
	res, fake := inCheck(t, `checkmuxer begin lint
		checkmuxer end lint 1
		journal=$(echo "$CHECKMUXER_STATE_DIR"/*/journal.jsonl)
		grep '"completed"' "$journal" >completed
		sed -i.bak '/"completed"/d' "$journal"
		mkfifo pipe
		checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		sleep 1
		cat completed >>"$journal"
		cat none.sarif >&5
		exec 5>&-
		wait $!`)
	wantContains(t, "stderr", res.Stderr, "no check run is made")

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("check run = %+v", run)
	}
}

func TestFindingsAfterAnEndWithoutATokenMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		GITHUB_TOKEN= CHECKMUXER_APP_CLIENT_ID=Iv1 CHECKMUXER_APP_PRIVATE_KEY=none checkmuxer end lint 0
		checkmuxer findings --format sarif --file one.sarif lint`)
	wantContains(t, "stderr", res.Stderr, "no check run is made", "src/a.go:3")

	if run := onlyCheckRun(t, fake); run.Status != "in_progress" {
		t.Errorf("check run = %+v", run)
	}
}

func TestFindingsAfterAnEndGitHubRefusedMakeNoCheckRun(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPatch, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})

	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: oneFinding()}, `checkmuxer begin lint
		checkmuxer end lint 0
		checkmuxer findings --format sarif lint; echo "findings $?"`)
	wantContains(t, "stdout", res.Stdout, "findings 1")
	wantContains(t, "stderr", res.Stderr, "no check run is made", "src/a.go:3")

	if runs := fake.CheckRuns(); len(runs) != 1 {
		t.Errorf("check runs = %+v, want the one of begin", runs)
	}
}

func TestABeginRejoiningAfterAnEndWithoutATokenTakesFindings(t *testing.T) {
	t.Parallel()

	res, fake := inCheck(t, `checkmuxer begin lint
		GITHUB_TOKEN= CHECKMUXER_APP_CLIENT_ID=Iv1 CHECKMUXER_APP_PRIVATE_KEY=none checkmuxer end lint 0
		checkmuxer begin lint
		checkmuxer findings --format sarif --file one.sarif lint; echo "findings $?"`)
	wantContains(t, "stdout", res.Stdout, "findings 1")
	// Taken by the check, not listed in place of being reported.
	wantContains(t, "stderr", res.Stderr, "lint: 1 finding: 1 failure.")
	wantLacks(t, "stderr", res.Stderr, "no check run is made")

	// Never a second check run, which could pass in its place.
	if run := onlyCheckRun(t, fake); run.Status != "in_progress" {
		t.Errorf("check run = %+v", run)
	}
}

func TestFindingsReadWhileAnEndHasNoTokenAreListed(t *testing.T) {
	t.Parallel()

	res, _ := inCheck(t, `checkmuxer begin lint
		mkfifo pipe
		checkmuxer findings --format sarif lint <pipe &
		exec 5>pipe
		sleep 1
		GITHUB_TOKEN= CHECKMUXER_APP_CLIENT_ID=Iv1 CHECKMUXER_APP_PRIVATE_KEY=none checkmuxer end lint 0
		cat one.sarif >&5
		exec 5>&-
		wait $!`)
	wantContains(t, "stderr", res.Stderr, "no check run is made", "src/a.go:3")
}

func TestFindingsAreReportedByTheOpenCheckOfTheirNamespace(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake).With("CHECKMUXER_NAMESPACE", "linux"))

	res := spec.Shell(t, spec.Options{Env: env, Dir: dir, Stdin: sarif()}, `
		checkmuxer begin lint
		checkmuxer findings --format sarif --code-scanning lint
		checkmuxer end lint 0
	`)
	wantExit(t, res, 0)

	wantCheckRuns(t, fake, "linux/lint")
	wantCategories(t, fake, "linux/lint/")
}
