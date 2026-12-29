package spec_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestMain(m *testing.M) {
	cleanup, err := spec.Build()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	code := m.Run()

	if err := cleanup(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = max(code, 1)
	}

	os.Exit(code)
}

func onlyCheckRun(t *testing.T, fake *githubfake.Server) githubfake.CheckRun {
	t.Helper()

	runs := fake.CheckRuns()
	if len(runs) != 1 {
		t.Fatalf("check runs = %+v, want exactly one", runs)
	}

	return runs[0]
}

func TestRunReportsASucceedingCommand(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "sh", "-c", "echo all good")

	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	if res.Stdout != "all good\n" {
		t.Errorf("stdout = %q", res.Stdout)
	}

	run := onlyCheckRun(t, fake)
	if run.Name != "lint" || run.HeadSHA != spec.HeadSHA || run.Status != "completed" || run.Conclusion != "success" {
		t.Errorf("check run = %+v", run)
	}

	if run.DetailsURL != "https://github.example/octo/repo/actions/runs/42/attempts/1" {
		t.Errorf("details_url = %q", run.DetailsURL)
	}
}

func TestRunReportsAFailingCommandWithItsOutput(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env},
		"run", "--name", "test", "--", "sh", "-c", "echo to stdout; echo to stderr >&2; exit 3")

	if res.ExitCode != 3 {
		t.Errorf("exit code = %d, want 3", res.ExitCode)
	}

	if res.Stdout != "to stdout\n" || !strings.Contains(res.Stderr, "to stderr\n") {
		t.Errorf("stdout = %q, stderr = %q", res.Stdout, res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" {
		t.Errorf("conclusion = %q, want failure", run.Conclusion)
	}

	if !strings.Contains(run.Output.Text, "to stdout") || !strings.Contains(run.Output.Text, "to stderr") {
		t.Errorf("output text = %q, want both streams' output", run.Output.Text)
	}

	if !strings.Contains(run.Output.Summary, "Exit code 3") {
		t.Errorf("summary = %q", run.Output.Summary)
	}
}

func TestRunOutsideActionsRunsTheCommandWithoutReporting(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", "")

	res := spec.Checkmuxer(t, spec.Options{Env: env},
		"run", "--", "sh", "-c", "echo out; echo err >&2; exit 4")

	stderr, last, _ := strings.Cut(res.Stderr, "\n")
	if res.ExitCode != 4 || res.Stdout != "out\n" || stderr != "err" ||
		!spec.IsResultLine(strings.TrimSuffix(last, "\n")) || !strings.Contains(last, "failure (exit code 4)") {
		t.Errorf("result = %+v, want the command's own output and exit code, then a line on its failure", res)
	}

	if reqs := fake.Requests(); len(reqs) != 0 {
		t.Errorf("API requests = %d, want none", len(reqs))
	}

	if files := spec.StateFiles(t, env); len(files) != 0 {
		t.Errorf("state files = %v, want none", files)
	}
}

func TestRunKeepsTheExitCodeWhenGitHubRefusesTheToken(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("GITHUB_TOKEN", "ghs_read_only")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "sh", "-c", "echo ran; exit 5")

	if res.ExitCode != 5 || res.Stdout != "ran\n" {
		t.Errorf("result = %+v, want the command run with its exit code", res)
	}

	if len(fake.CheckRuns()) != 0 {
		t.Error("a check run was created with a refused token")
	}

	if !strings.Contains(res.Stderr, "isn't reported") {
		t.Errorf("stderr = %q, want a note that the check isn't reported", res.Stderr)
	}
}

func TestRunNamesTheCheck(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"--name wins", []string{"CHECKMUXER_RUN_NAME", "variable"}, []string{"--name", "given"}, "given"},
		{"an empty --name, over the variable", []string{"CHECKMUXER_RUN_NAME", "variable"}, []string{"--name="}, "true"},
		{"then CHECKMUXER_RUN_NAME", []string{"CHECKMUXER_RUN_NAME", "variable"}, nil, "variable"},
		{"then the command's base name", nil, nil, "true"},
		{"whatever a task runner says", []string{"MISE_TASK_NAME", "mise", "npm_lifecycle_event", "npm"}, nil, "true"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(tt.env...)
			args := append(append([]string{"run"}, tt.args...), "--", "/bin/true")

			spec.Checkmuxer(t, spec.Options{Env: env}, args...)

			if got := onlyCheckRun(t, fake).Name; got != tt.want {
				t.Errorf("name = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRunPassesSIGTERMOnAndCancelsTheCheck(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	ready := filepath.Join(t.TempDir(), "ready")

	script := fmt.Sprintf(`trap 'echo got TERM; exit 7' TERM; touch %q; while :; do sleep 0.05; done`, ready)
	proc := spec.StartCheckmuxer(t, spec.Options{Env: env, Timeout: 15 * time.Second},
		"run", "--name", "slow", "--", "sh", "-c", script)

	spec.WaitForFile(t, ready)

	if err := proc.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	if res.TimedOut {
		t.Fatal("checkmuxer still running 15s after SIGTERM")
	}

	if res.ExitCode != 7 || !strings.Contains(res.Stdout, "got TERM") {
		t.Errorf("result = %+v, want the command to get SIGTERM and exit 7", res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "cancelled" {
		t.Errorf("conclusion = %q, want cancelled", run.Conclusion)
	}
}

// Under nohup, or as a background job, a hangup or Ctrl-C stops nothing.
func TestRunLeavesIgnoredSignalsIgnored(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.StartIgnoring(t, spec.Options{Env: env}, "run", "--name", "lint", "--",
		"sh", "-c", "kill -HUP $PPID $$; kill -INT $PPID $$; echo survived").Wait()

	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "survived") {
		t.Errorf("result = %+v, want the command to run to its end", res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" {
		t.Errorf("conclusion = %q, want success", run.Conclusion)
	}
}

func TestRunPassesStdinOn(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	script := "x=1\nif [ \"$x\" = 1 ]; then echo from heredoc; fi\nexit 6\n"

	res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: script}, "run", "--name", "script", "--", "sh", "-eu")

	if res.ExitCode != 6 || res.Stdout != "from heredoc\n" {
		t.Errorf("result = %+v, want the script on stdin run", res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("conclusion = %q, want failure", run.Conclusion)
	}
}

func TestRunDryRunMakesNoAPICalls(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_DRY_RUN", "true")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "sh", "-c", "exit 2")

	if res.ExitCode != 2 {
		t.Errorf("exit code = %d, want 2", res.ExitCode)
	}

	if reqs := fake.Requests(); len(reqs) != 0 {
		t.Errorf("API requests = %d, want none", len(reqs))
	}

	for _, want := range []string{"DRY RUN: would create check run \"lint\"", "DRY RUN: would complete check run \"lint\""} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("stderr = %q, want %q", res.Stderr, want)
		}
	}
}

func TestManyRunsAtOnceEachGetOneCheckRun(t *testing.T) {
	t.Parallel()

	const runs = 24

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	var wg sync.WaitGroup

	results := make([]spec.Result, runs)

	for i := range runs {
		wg.Go(func() {
			name := "same"
			if i%2 == 0 {
				name = fmt.Sprintf("task-%d", i)
			}

			results[i] = spec.Checkmuxer(t, spec.Options{Env: env},
				"run", "--name", name, "--", "sh", "-c", fmt.Sprintf("echo %d; exit %d", i, i%3))
		})
	}

	wg.Wait()

	for i, res := range results {
		if res.ExitCode != i%3 {
			t.Errorf("run %d: exit code = %d, want %d", i, res.ExitCode, i%3)
		}
	}

	checkRuns := fake.CheckRuns()
	if len(checkRuns) != runs {
		t.Fatalf("check runs = %d, want %d", len(checkRuns), runs)
	}

	for _, cr := range checkRuns {
		if cr.Status != "completed" || cr.Updates != 1 {
			t.Errorf("check run %d: status %q after %d updates, want completed once", cr.ID, cr.Status, cr.Updates)
		}
	}

	records, errs := spec.Journal(t, env)
	if len(errs) != 0 {
		t.Errorf("journal errors: %v", errs)
	}

	if len(records) != 3*runs {
		t.Errorf("journal records = %d, want %d", len(records), 3*runs)
	}
}

func TestRunRetriesWhenGitHubStumbles(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/octo/repo/check-runs", Times: 1, Status: http.StatusBadGateway})
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "flaky", "--", "true")

	if res.ExitCode != 0 {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" {
		t.Errorf("conclusion = %q, want success", run.Conclusion)
	}
}

func TestRunReportsTheCommandWhenItsStdoutIsAClosedPipe(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	// The reader of checkmuxer's stdout exits at once, so its writes fail.
	res := spec.Run(t, spec.Options{Env: env}, "bash", "-c",
		`checkmuxer run --name lint -- sh -c 'sleep 0.5; echo first; echo second' | true; echo "exit=${PIPESTATUS[0]}" >&2`)

	if !strings.Contains(res.Stderr, "exit=0\n") {
		t.Fatalf("stderr = %q, want checkmuxer to exit 0", res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Status != "completed" || run.Conclusion != "success" || !strings.Contains(run.Output.Text, "second") {
		t.Errorf("check run = %+v", run)
	}
}

func TestRunLeavesTheCommandToDieOfSIGPIPE(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc/self/status here")
	}

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "sh", "-c", "grep ^SigIgn: /proc/self/status")

	_, mask, ok := strings.Cut(strings.TrimSpace(res.Stdout), "\t")
	if res.ExitCode != 0 || !ok {
		t.Fatalf("exit code = %d, stdout = %q, stderr = %s", res.ExitCode, res.Stdout, res.Stderr)
	}

	ignored, err := strconv.ParseUint(mask, 16, 64)
	if err != nil {
		t.Fatal(err)
	}

	if ignored&(1<<(syscall.SIGPIPE-1)) != 0 {
		t.Errorf("the command ignores SIGPIPE: SigIgn = %s", mask)
	}
}

func TestRunNamesTheCheckInItsNamespace(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"CHECKMUXER_NAMESPACE", []string{"CHECKMUXER_NAMESPACE", "linux"}, nil, "linux/lint"},
		{"--namespace over it", []string{"CHECKMUXER_NAMESPACE", "linux"}, []string{"--namespace", "macos"}, "macos/lint"},
		{"an empty --namespace over it", []string{"CHECKMUXER_NAMESPACE", "linux"}, []string{"--namespace="}, "lint"},
		{"a blank variable", []string{"CHECKMUXER_NAMESPACE", "  "}, nil, "lint"},
		{"nested, with its ends trimmed", nil, []string{"--namespace", "/linux/py3.12/"}, "linux/py3.12/lint"},
		{"its ends trimmed of / whatever the separator", nil, []string{"--namespace", " /linux:/ ", "--namespace-separator", ":"}, "linux::lint"},
		{"the variable keeps the space around it", []string{"CHECKMUXER_NAMESPACE_SEPARATOR", " / "}, []string{"--namespace", "linux"}, "linux / lint"},
		{"a blank separator variable", []string{"CHECKMUXER_NAMESPACE_SEPARATOR", "  "}, []string{"--namespace", "linux"}, "linux/lint"},
		{"a separator of its own", []string{"CHECKMUXER_NAMESPACE_SEPARATOR", ":"}, []string{"--namespace", "linux"}, "linux:lint"},
		{"--namespace-separator over it", []string{"CHECKMUXER_NAMESPACE_SEPARATOR", ":"}, []string{"--namespace", "linux", "--namespace-separator", " / "}, "linux / lint"},
		{"a bad variable is left out", []string{"CHECKMUXER_NAMESPACE", "a\nb"}, nil, "lint"},
		{"a bad separator variable is left out", []string{"CHECKMUXER_NAMESPACE_SEPARATOR", "a\tb"}, []string{"--namespace", "linux"}, "linux/lint"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("CHECKMUXER_COLOR", "never").With(tt.env...)
			args := append(append([]string{"run", "--name", "lint"}, tt.args...), "--", "/bin/true")

			res := spec.Checkmuxer(t, spec.Options{Env: env}, args...)
			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, " "+tt.want+": success")

			run := onlyCheckRun(t, fake)
			if run.Name != tt.want || run.Output.Title != tt.want+": success" {
				t.Errorf("name = %q, title = %q, want %q", run.Name, run.Output.Title, tt.want)
			}
		})
	}
}

func TestANamespaceOutsideActionsOnlyChangesTheResultLine(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_NAMESPACE", "linux")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "linux/lint: success")

	if files := spec.StateFiles(t, env); len(files) != 0 {
		t.Errorf("state files = %q, want none", files)
	}
}

func TestANameOverGitHubsLimitIsSentAndWarnedOf(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	name := strings.Repeat("é", 512)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--namespace", "linux", "--name", name, "--", "true")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "1024 bytes")
	wantCheckRuns(t, fake, "linux/"+name)
}
