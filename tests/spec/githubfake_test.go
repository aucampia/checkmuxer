package spec_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestGitHubFakeRunRunsACommandAgainstTheFake(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	res := spec.GitHubFake(t, opts, "run", "-C", dir, "-e", "CHECK_NAME=lint", "-e", "LIST=a,b", "-e", "PREFIXED=x:${CHECK_NAME}", "--",
		"sh", "-c", `echo "$LIST $PREFIXED" > list; checkmuxer run --name "$CHECK_NAME" -- sh -c 'echo linted; exit 2'`)

	if res.ExitCode != 2 {
		t.Errorf("exit code = %d, want the command's, 2: %+v", res.ExitCode, res)
	}

	if list, err := os.ReadFile(filepath.Join(dir, "list")); err != nil || string(list) != "a,b x:lint\n" {
		t.Errorf("the command's directory holds list %q (%v), want -C and -e to give it a,b x:lint", list, err)
	}

	for _, want := range []string{`"lint": in_progress`, `"lint": completed failure (Exit code 2`, "1 check runs", "env PREFIXED=x:${CHECK_NAME}"} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("github fake printed %q, want %q", res.Stderr, want)
		}
	}
}

func TestGitHubFakeRunLeavesIgnoredSignalsIgnored(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	res := spec.StartIgnoring(t, opts, "github", "fake", "run", "--no-report", "--",
		"sh", "-c", "kill -HUP $PPID $$; kill -INT $PPID $$; echo survived").Wait()

	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "survived") {
		t.Errorf("result = %+v, want the command to run to its end", res)
	}
}

// finalize waits out the fake's rate limit until a SIGTERM stops it.
func TestGitHubFakeRunPassesSIGTERMOnToFinalize(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t).With("TMPDIR", tmp), Timeout: 20 * time.Second}

	proc := spec.StartGitHubFake(t, opts, "run", "--no-report", "--fail", "PATCH check-runs 429 x1000", "--",
		"checkmuxer", "begin", "lint")
	proc.WaitForStderr(t, regexp.MustCompile(`PATCH \S+ 429`))

	if err := proc.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	for _, want := range []string{"checkmuxer finalize: signal: terminated", `"lint": in_progress`} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("result = %+v, want %q", res, want)
		}
	}

	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Errorf("left in the temporary directory: %v, %v", left, err)
	}
}

// As mise does, when another task fails.
func TestGitHubFakeRunFinalizesAfterASIGTERMToItsProcessGroup(t *testing.T) {
	t.Parallel()

	ready := filepath.Join(t.TempDir(), "ready")
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	proc := spec.StartGitHubFake(t, opts, "run", "--no-report", "--",
		"sh", "-c", `checkmuxer begin lint && touch "$1" && exec sleep 15`, "sh", ready)
	spec.WaitForFile(t, ready)

	if err := proc.SignalGroup(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	if res.ExitCode != 128+int(syscall.SIGTERM) || !strings.Contains(res.Stderr, `"lint": completed cancelled`) {
		t.Errorf("result = %+v, want finalize to cancel the check run", res)
	}
}

func TestGitHubFakeServeLeavesIgnoredSignalsIgnored(t *testing.T) {
	t.Parallel()

	envFile := filepath.Join(t.TempDir(), "fake.env")
	server := spec.StartIgnoring(t, spec.Options{Timeout: 20 * time.Second},
		"github", "fake", "serve", "--no-report", "--env-file", envFile)

	spec.WaitForFile(t, envFile)

	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT} {
		if err := server.SignalGroup(sig); err != nil {
			t.Fatal(err)
		}
	}

	// Time for a serve that catches them to stop.
	time.Sleep(200 * time.Millisecond)

	exports, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}

	env := spec.ParseExports(string(exports)).With("CHECKMUXER_STATE_DIR", t.TempDir())

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
	if res.ExitCode != 0 || strings.Contains(res.Stderr, "isn't reported") {
		t.Errorf("result = %+v, want serve still serving", res)
	}

	if err := server.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	if log := server.Wait(); log.ExitCode != 0 {
		t.Errorf("serve = %+v, want SIGTERM to stop it", log)
	}
}

func TestGitHubFakeRunHidesTheJobItRunsIn(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	outer := map[string]string{
		"GITHUB_RUN_ID": "99", "GITHUB_SERVER_URL": "https://github.example", "GITHUB_STEP_SUMMARY": filepath.Join(dir, "summary"),
		"RUNNER_TEMP": dir, "CHECKMUXER_SCOPE": "job", "CHECKMUXER_TOKEN": "ghp_real",
	}

	env := spec.LocalEnv(t)
	for name, value := range outer {
		env = env.With(name, value)
	}

	opts := spec.Options{Env: env, Timeout: 20 * time.Second}

	res := spec.GitHubFake(t, opts, "run", "-C", dir, "-e", "GITHUB_JOB=given", "--", "sh", "-c", "env > env")
	if res.ExitCode != 0 {
		t.Fatalf("github fake: %+v", res)
	}

	data, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for line := range strings.SplitSeq(string(data), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			got[name] = value
		}
	}

	for name, value := range outer {
		if got[name] == value {
			t.Errorf("the command got %s=%s from the job github fake ran in", name, value)
		}
	}

	// The fake's own job gives it a RUNNER_TEMP and a step summary.
	for _, name := range []string{"RUNNER_TEMP", "GITHUB_STEP_SUMMARY"} {
		if !strings.Contains(got[name], "checkmuxer-fake-job-") {
			t.Errorf("the command's %s = %q, want one in the fake's own job", name, got[name])
		}
	}

	for name, want := range map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_REPOSITORY": "octo/example", "GITHUB_JOB": "given"} {
		if got[name] != want {
			t.Errorf("the command's %s = %q, want %q", name, got[name], want)
		}
	}

	if got["HOME"] == "" {
		t.Error("the command's env lacks HOME")
	}
}

func TestGitHubFakeReportIsTheSameOnEveryRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	script := `checkmuxer run --name "b check" -- sh -c "echo in $PWD; sleep 0.0$$"
		checkmuxer run --name "a check" -- sh -c 'echo failed >&2; exit 3' &
		checkmuxer run --name "c check" -- true
		wait`

	reports := make([]string, 0, 2)

	for i := range 2 {
		report := filepath.Join(t.TempDir(), "report.md")

		res := spec.GitHubFake(t, opts, "run", "--report", report, "-C", dir, "--", "sh", "-c", script)
		if res.ExitCode != 0 {
			t.Fatalf("run %d: %+v", i, res)
		}

		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}

		reports = append(reports, string(data))
	}

	if reports[0] != reports[1] {
		t.Errorf("the reports differ:\n%s\n----\n%s", reports[0], reports[1])
	}

	for _, want := range []string{"made 3 check runs: ✅ 2 success, ❌ 1 failure.", "## ❌ a check", "## ✅ c check", "- `name`: `a check`", "- `conclusion`: failure", "`output.text`:", "failed", "Exit code 3 after [duration].", "in .\n"} {
		if !strings.Contains(reports[0], want) {
			t.Errorf("report lacks %q:\n%s", want, reports[0])
		}
	}

	if a, b, c := strings.Index(reports[0], " a check\n"), strings.Index(reports[0], " b check\n"), strings.Index(reports[0], " c check\n"); a >= b || b >= c {
		t.Errorf("report doesn't list the check runs by name:\n%s", reports[0])
	}

	if strings.Contains(reports[0], "in "+dir) || strings.Contains(reports[0], "127.0.0.1") {
		t.Errorf("report holds the directory or the fake's address:\n%s", reports[0])
	}
}

func TestGitHubFakeServeTakesCheckRunsFromAShell(t *testing.T) {
	t.Parallel()

	envFile := filepath.Join(t.TempDir(), "fake.env")
	server := spec.StartGitHubFake(t, spec.Options{Timeout: 20 * time.Second}, "serve", "--env-file", envFile)

	spec.WaitForFile(t, envFile)

	exports, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}

	env := spec.ParseExports(string(exports)).With("CHECKMUXER_STATE_DIR", t.TempDir())

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "sh", "-c", "echo linted; exit 2")
	if res.ExitCode != 2 || strings.Contains(res.Stderr, "isn't reported") {
		t.Errorf("result = %+v, want the check reported and exit code 2", res)
	}

	server.KillSession()
	log := server.Wait()

	if !strings.Contains(log.Stdout, "export GITHUB_API_URL=http://") {
		t.Errorf("serve printed %q, want the exports", log.Stdout)
	}

	for _, want := range []string{`"lint": in_progress`, `"lint": completed failure (Exit code 2`} {
		if !strings.Contains(log.Stderr, want) {
			t.Errorf("serve logged %q, want %q", log.Stderr, want)
		}
	}
}

func TestGitHubFakeRunKeepsItsCommandsWorkflowCommandsFromTheJob(t *testing.T) {
	t.Parallel()

	// Without a newline at its end, as go-task's colour reset leaves it.
	script := "printf '::error::fake'"

	t.Run("in a GitHub Actions job", func(t *testing.T) {
		t.Parallel()

		opts := spec.Options{Env: spec.LocalEnv(t).With("GITHUB_ACTIONS", "true"), Timeout: 20 * time.Second}

		res := spec.GitHubFake(t, opts, "run", "--", "sh", "-c", script)

		_, rest, _ := strings.Cut(res.Stdout, "::stop-commands::")
		resumeToken, _, _ := strings.Cut(rest, "\n")

		want := "\n::stop-commands::" + resumeToken + "\n::error::fake\n::" + resumeToken + "::\n"
		if resumeToken == "" || res.Stdout != want {
			t.Errorf("stdout = %q, want the command's output between ::stop-commands:: and its resume, each on a line of its own", res.Stdout)
		}
	})

	t.Run("outside one", func(t *testing.T) {
		t.Parallel()

		opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

		if res := spec.GitHubFake(t, opts, "run", "--", "sh", "-c", script); res.Stdout != "::error::fake" {
			t.Errorf("stdout = %q, want only the command's output", res.Stdout)
		}
	})
}

func TestGitHubFakeRunReportDirNameNamesTheDirectory(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	dir := t.TempDir()

	for format, want := range map[string]string{"markdown": "ran in\n`examples/demo`,", "json": `"dir": "examples/demo"`} {
		report := filepath.Join(t.TempDir(), "report")

		res := spec.GitHubFake(t, opts, "run", "-C", dir, "--report", report, "--report-format", format,
			"--report-dir-name", "examples/demo", "--", "checkmuxer", "run", "--name", "lint", "--", "pwd")
		if res.ExitCode != 0 {
			t.Fatalf("github fake: %+v", res)
		}

		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(data), want) || strings.Contains(string(data), dir) {
			t.Errorf("%s report, want %q and not %q:\n%s", format, want, dir, data)
		}
	}
}

// reportPath is the path run printed as the last line of stderr, or "".
func reportPath(stderr string) string {
	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
	path, _ := strings.CutPrefix(lines[len(lines)-1], "checkmuxer: fake: report: ")

	if path == lines[len(lines)-1] {
		return ""
	}

	return path
}

func TestGitHubFakeRunWritesTheReportToATemporaryFileByDefault(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	script := `checkmuxer run --name lint -- sh -c 'echo linted; exit 2'`

	res := spec.GitHubFake(t, opts, "run", "-C", dir, "--", "sh", "-c", script)

	path := reportPath(res.Stderr)
	if res.ExitCode != 2 || !strings.HasPrefix(filepath.Base(path), "checkmuxer-fake-report-") || filepath.Ext(path) != ".md" {
		t.Fatalf("exit code = %d, report path = %q, want 2 and a checkmuxer-fake-report-*.md file: %s", res.ExitCode, path, res.Stderr)
	}

	removeAtCleanup(t, path)

	given := filepath.Join(t.TempDir(), "report.md")
	if res := spec.GitHubFake(t, opts, "run", "-C", dir, "--report", given, "--", "sh", "-c", script); reportPath(res.Stderr) != given {
		t.Fatalf("with --report, the last line of stderr names %q, want %q", reportPath(res.Stderr), given)
	}

	byDefault, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	withReport, err := os.ReadFile(given)
	if err != nil {
		t.Fatal(err)
	}

	if string(byDefault) != string(withReport) || !strings.Contains(string(byDefault), "## ❌ lint") {
		t.Errorf("the default report differs from --report's, or lacks the check run:\n%s\n----\n%s", byDefault, withReport)
	}
}

func TestGitHubFakeRunNoReportWritesNone(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	res := spec.GitHubFake(t, opts, "run", "--no-report", "--", "checkmuxer", "run", "--name", "lint", "--", "true")
	if res.ExitCode != 0 || strings.Contains(res.Stderr, "report:") {
		t.Errorf("exit code = %d, stderr = %s; want 0 and no report", res.ExitCode, res.Stderr)
	}
}

func TestGitHubFakeFlagsThatDontFitAreUsageErrors(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	for _, args := range [][]string{
		{"--report", "x.md", "--no-report"},
		{"--repo", "not-a-repository"},
		{"--head-sha", "abc"},
		{"--fail", "PATCH check-runs"},
		{"--fail", "PATCH check-runs 999"},
		{"--fail", "PATCH check-runs 502 twice"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			res := spec.GitHubFake(t, opts, append(append([]string{"run"}, args...), "--", "true")...)
			if res.ExitCode != 2 {
				t.Errorf("exit code = %d, want 2: %s", res.ExitCode, res.Stderr)
			}
		})
	}
}

func TestGitHubFakeRunPassesTheCommandsOwnFlagsToIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}

	res := spec.GitHubFake(t, opts, "run", "-C", dir, "--no-report", "--",
		"sh", "-c", `echo "$@" > args`, "sh", "-C", "elsewhere", "-e", "X=1", "--report", "theirs.md", "--quiet")
	if res.ExitCode != 0 {
		t.Fatalf("github fake: %+v", res)
	}

	if args, err := os.ReadFile(filepath.Join(dir, "args")); err != nil || string(args) != "-C elsewhere -e X=1 --report theirs.md --quiet\n" {
		t.Errorf("the command got %q (%v), want its own -C, -e, --report and --quiet", args, err)
	}

	if strings.Contains(res.Stderr, "report: ") || strings.Contains(res.Stderr, "fake: env X=1") {
		t.Errorf("run acted on the command's flags: %s", res.Stderr)
	}
}

func TestGitHubFakeServeWritesTheReportWhenInterrupted(t *testing.T) {
	t.Parallel()

	envFile := filepath.Join(t.TempDir(), "fake.env")
	report := filepath.Join(t.TempDir(), "report.md")
	server := spec.StartGitHubFake(t, spec.Options{Timeout: 20 * time.Second}, "serve", "--env-file", envFile, "--report", report)

	spec.WaitForFile(t, envFile)

	exports, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}

	env := spec.ParseExports(string(exports)).With("CHECKMUXER_STATE_DIR", t.TempDir())
	spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "sh", "-c", "exit 2")

	if err := server.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	if log := server.Wait(); reportPath(log.Stderr) != report {
		t.Errorf("serve's last line of stderr names %q, want %q: %s", reportPath(log.Stderr), report, log.Stderr)
	}

	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"# Check runs reported to `checkmuxer github fake serve`", "It took 1 check run: ❌ 1 failure.", "## ❌ lint"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("report lacks %q:\n%s", want, data)
		}
	}
}

func TestGitHubFakeLogsEachRequest(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	script := `checkmuxer run --name lint -- true
		GITHUB_TOKEN=ghs_wrong checkmuxer run --name other -- true`

	res := spec.GitHubFake(t, opts, "run", "--no-report", "--", "sh", "-c", script)
	if res.ExitCode != 0 {
		t.Fatalf("github fake: %+v", res)
	}

	for _, want := range []string{
		`checkmuxer: fake: POST /repos/octo/example/check-runs 201: check run 1001 "lint": in_progress`,
		`checkmuxer: fake: PATCH /repos/octo/example/check-runs/1001 200: check run 1001 "lint": completed success`,
		"checkmuxer: fake: POST /repos/octo/example/check-runs 401: Bad credentials",
		"checkmuxer: fake: 1 check runs",
	} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("github fake printed %q, want %q", res.Stderr, want)
		}
	}

	quiet := spec.GitHubFake(t, opts, "run", "--no-report", "--quiet", "--", "sh", "-c", script)
	if strings.Contains(quiet.Stderr, "checkmuxer: fake: POST ") || !strings.Contains(quiet.Stderr, "checkmuxer: fake: 1 check runs") {
		t.Errorf("with --quiet, github fake printed %q, want the summary without the request log", quiet.Stderr)
	}
}

func TestGitHubFakeReportHoldsCodeScanningUploads(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	report := filepath.Join(t.TempDir(), "report.md")

	args := append([]string{"run", "-C", dir, "--report", report, "--", "checkmuxer", "run", "--findings-format", "sarif", "--code-scanning", "--name", "zizmor", "--"},
		printing(t, sarif(sarifResult{"Z1", "error", "a.yml", "injection", 3, 3}), 0)...)

	res := spec.GitHubFake(t, opts, args...)
	if !strings.Contains(res.Stderr, "POST /repos/octo/example/code-scanning/sarifs 202: SARIF upload sarif-1 for refs/heads/main, 1 results") {
		t.Errorf("github fake didn't log the upload: %s", res.Stderr)
	}

	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"## 🔍 Code scanning upload from zizmor", "- `ref`: `refs/heads/main`", "- `checkout_uri`: file://.", "- `results[]`: error `Z1` at `a.yml` line 3: injection"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("report lacks %q:\n%s", want, data)
		}
	}
}

func TestGitHubFakeJSONReportIsTheSameOnEveryRun(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	script := `checkmuxer run --name lint -- sh -c "echo in $PWD; exit 2"`

	reports := make([]string, 0, 2)

	for i := range 2 {
		res := spec.GitHubFake(t, opts, "run", "-C", dir, "--report-format", "json", "--", "sh", "-c", script)

		path := reportPath(res.Stderr)
		if filepath.Ext(path) != ".json" {
			t.Fatalf("run %d: report path = %q, want a .json file: %s", i, path, res.Stderr)
		}

		removeAtCleanup(t, path)

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}

		reports = append(reports, string(data))
	}

	if reports[0] != reports[1] {
		t.Errorf("the reports differ:\n%s\n----\n%s", reports[0], reports[1])
	}

	var report struct {
		ExitCode  int `json:"exit_code"`
		CheckRuns []struct {
			ID         string `json:"id"`
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			Output     struct {
				Text string `json:"text"`
			} `json:"output"`
		} `json:"check_runs"`
		SARIFUploads []any `json:"sarif_uploads"`
	}

	if err := json.Unmarshal([]byte(reports[0]), &report); err != nil {
		t.Fatalf("the report isn't JSON: %v\n%s", err, reports[0])
	}

	if report.ExitCode != 2 || len(report.CheckRuns) != 1 || report.SARIFUploads == nil {
		t.Fatalf("report = %+v, want exit code 2, one check run and an empty list of uploads", report)
	}

	if cr := report.CheckRuns[0]; cr.ID != "[set]" || cr.Name != "lint" || cr.Conclusion != "failure" || !strings.Contains(cr.Output.Text, "in .") {
		t.Errorf("check run = %+v, want lint's failure, its id shown only as set and the directory as .", cr)
	}
}

func TestGitHubFakePosesAsTheRepositoryAndCommitGiven(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 20 * time.Second}
	sha := strings.Repeat("ab", 20)
	script := `env > env
		checkmuxer run --name lint -- true
		GITHUB_REPOSITORY=other/repo checkmuxer run --name elsewhere -- true`

	res := spec.GitHubFake(t, opts, "run", "-C", dir, "--repo", "me/mine", "--head-sha", sha, "--report-format", "json", "--", "sh", "-c", script)
	if res.ExitCode != 0 {
		t.Fatalf("github fake: %+v", res)
	}

	removeAtCleanup(t, reportPath(res.Stderr))

	env, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"GITHUB_REPOSITORY=me/mine\n", "CHECKMUXER_HEAD_SHA=" + sha + "\n"} {
		if !strings.Contains(string(env), want) {
			t.Errorf("the command's env lacks %s", want)
		}
	}

	if !strings.Contains(res.Stderr, "POST /repos/other/repo/check-runs 404") {
		t.Errorf("a request for another repository wasn't refused with 404: %s", res.Stderr)
	}

	data, err := os.ReadFile(reportPath(res.Stderr))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(data), `"head_sha": "`+sha+`"`) || strings.Contains(string(data), `"name": "elsewhere"`) {
		t.Errorf("report = %s, want only lint, on %s", data, sha)
	}
}

func TestGitHubFakeFailFailsTheRequestsGiven(t *testing.T) {
	t.Parallel()

	opts := spec.Options{Env: spec.LocalEnv(t), Timeout: 60 * time.Second}

	t.Run("twice, which checkmuxer retries", func(t *testing.T) {
		t.Parallel()

		res := spec.GitHubFake(t, opts, "run", "--no-report", "--fail", "PATCH check-runs 502 x2", "--", "checkmuxer", "run", "--name", "lint", "--", "true")
		if res.ExitCode != 0 {
			t.Fatalf("github fake: %+v", res)
		}

		if n := strings.Count(res.Stderr, "PATCH /repos/octo/example/check-runs/1001 502 (--fail)"); n != 2 {
			t.Errorf("the log marks %d failed updates, want 2: %s", n, res.Stderr)
		}

		if !strings.Contains(res.Stderr, `fake:   check run 1001 "lint": completed success`) {
			t.Errorf("the check run didn't complete after the retries: %s", res.Stderr)
		}
	})

	t.Run("always", func(t *testing.T) {
		t.Parallel()

		res := spec.GitHubFake(t, opts, "run", "--no-report", "--fail", "PATCH check-runs 422 x*", "--", "checkmuxer", "run", "--name", "lint", "--", "true")

		if !strings.Contains(res.Stderr, `fake:   check run 1001 "lint": in_progress`) {
			t.Errorf("the check run didn't stay incomplete: %s", res.Stderr)
		}
	})
}

func TestGitHubFakeRunRunsAsAJobThatEndsWithFinalize(t *testing.T) {
	t.Parallel()

	// The PATH given to run has no checkmuxer on it: run puts its own
	// there.
	opts := spec.Options{Env: spec.LocalEnv(t).With("PATH", "/usr/bin:/bin"), Timeout: 30 * time.Second}
	script := `command -v checkmuxer > /dev/null || { echo "no checkmuxer on PATH" >&2; exit 9; }
		checkmuxer run --name lint -- true
		checkmuxer begin left-open`

	t.Run("finalize cancels what the command left open", func(t *testing.T) {
		t.Parallel()

		report := filepath.Join(t.TempDir(), "report.md")

		res := spec.GitHubFake(t, opts, "run", "--report", report, "--", "sh", "-c", script)
		if res.ExitCode != 0 {
			t.Fatalf("github fake: %+v", res)
		}

		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}

		for _, want := range []string{
			"## 🚫 left-open", "- `conclusion`: cancelled",
			"## 📋 Step summary", "### Checks",
			"- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]",
			"- 🚫 [left-open](https://github.com/octo/example/runs/[id]): cancelled in [duration]",
		} {
			if !strings.Contains(string(data), want) {
				t.Errorf("report lacks %q:\n%s", want, data)
			}
		}
	})

	t.Run("--no-finalize leaves it open", func(t *testing.T) {
		t.Parallel()

		report := filepath.Join(t.TempDir(), "report.md")

		res := spec.GitHubFake(t, opts, "run", "--no-finalize", "--report", report, "--", "sh", "-c", script)
		if res.ExitCode != 0 {
			t.Fatalf("github fake: %+v", res)
		}

		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(data), "## ⏳ left-open") || strings.Contains(string(data), "Step summary") {
			t.Errorf("report = %s, want left-open in progress and no step summary", data)
		}
	})
}
