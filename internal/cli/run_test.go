package cli_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// sarif is a SARIF document with n results, each without a region when
// line is 0.
func sarif(n, line int) string {
	region := ""
	if line > 0 {
		region = fmt.Sprintf(`,"region":{"startLine":%d}`, line)
	}

	result := `{"ruleId":"r1","level":"error","message":{"text":"bad"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"a.go"}` +
		region + `}}]}`
	results := strings.TrimSuffix(strings.Repeat(result+",", n), ",")

	return `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"t"}},"results":[` + results + `]}]}`
}

func TestFailedAnnotationBatchLeavesTheCheckRunCompleted(t *testing.T) {
	t.Parallel()

	add := []string{"findings", "--format", "sarif", "--file", "doc", "k"}

	for name, calls := range map[string][][]string{
		"run":      {{"run", "--findings-format", "sarif", "--name", "k", "--", "cat", "doc"}},
		"end":      {{"begin", "k"}, add, {"end", "k", "0"}},
		"findings": {add},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			fake := spec.Fake(t)
			fake.Fail(githubfake.Failure{
				Method: http.MethodPatch, PathPrefix: "/repos/", After: 1, Times: 1, Status: http.StatusUnprocessableEntity,
			})
			env := spec.ActionsEnv(t, fake).With("GITHUB_WORKSPACE", dir, "CHECKMUXER_SCOPE", "s")

			var stderr strings.Builder

			for _, args := range append(calls, []string{"finalize"}) {
				// findings rejects a file older than the check's begin, so write it anew after that.
				if err := os.WriteFile(filepath.Join(dir, "doc"), []byte(sarif(60, 1)), 0o600); err != nil {
					t.Fatal(err)
				}

				stderr.WriteString(spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...).Stderr)
			}

			wantContains(t, "stderr", stderr.String(), "[checkmuxer] k: the check run is completed, but some annotations are missing")

			wantContains(t, "stderr", stderr.String(), "a.go:1")

			if run := onlyCheckRun(t, fake); run.Conclusion != "failure" || len(run.Annotations) != 50 {
				t.Errorf("conclusion = %q with %d annotations, want failure with 50", run.Conclusion, len(run.Annotations))
			}
		})
	}
}

func TestRunWithNoCommandAfterTheDashesFails(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "run", "--name", "x", "--")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "no command given after --")

	if runs := fake.CheckRuns(); len(runs) != 0 {
		t.Errorf("check runs = %+v", runs)
	}
}

func TestRunOfACommandThatCantStart(t *testing.T) {
	t.Parallel()

	for name, reported := range map[string]string{"reported": "true", "unreported": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", reported)
			res := spec.Checkmuxer(t, spec.Options{Env: env},
				"run", "--findings-format", "sarif", "--", "no-such-command")

			wantExit(t, res, 127)
			wantContains(t, "stderr", res.Stderr, `"no-such-command": executable file not found`)

			switch {
			case reported == "":
				if runs := fake.CheckRuns(); len(runs) != 0 {
					t.Errorf("check runs = %+v, want none", runs)
				}
			case onlyCheckRun(t, fake).Conclusion != "failure":
				t.Errorf("check runs = %+v", fake.CheckRuns())
			}
		})
	}
}

func TestRunOfACommandKilledByASignal(t *testing.T) {
	t.Parallel()

	for _, sig := range []struct {
		name string
		sig  syscall.Signal
	}{{"INT", syscall.SIGINT}, {"TERM", syscall.SIGTERM}, {"HUP", syscall.SIGHUP}} {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)},
				"run", "--name", "k", "--", "sh", "-c", "kill -"+sig.name+" $$")

			if res.Signal != sig.sig {
				t.Errorf("result = %+v, want it ended by %v", res, sig.sig)
			}

			run := onlyCheckRun(t, fake)
			if run.Conclusion != "cancelled" || !strings.Contains(run.Output.Summary, "Killed by ") {
				t.Errorf("check run = %+v, want cancelled, killed", run)
			}
		})
	}
}

func TestRunReportsNothingWithoutAUsableCredential(t *testing.T) {
	t.Parallel()

	for name, set := range map[string][]string{
		"a bad app key": {"GITHUB_TOKEN", "", "CHECKMUXER_APP_CLIENT_ID", "Iv1", "CHECKMUXER_APP_PRIVATE_KEY", "not a key"},
		"a bad API URL": {"GITHUB_API_URL", "://nowhere"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(set...)

			res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "n", "--", "sh", "-c", "echo ran; exit 3")
			wantExit(t, res, 3)
			wantContains(t, "stdout", res.Stdout, "ran")
			wantContains(t, "stderr", res.Stderr, "n: reporting is off")

			if state := spec.StateFiles(t, env); len(state) != 0 {
				t.Errorf("state = %v", state)
			}

			res = spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "n")
			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "n: reporting is off")

			if runs := fake.CheckRuns(); len(runs) != 0 {
				t.Errorf("check runs = %+v", runs)
			}

			// Only that the begin couldn't report, for findings.
			records, _ := spec.Journal(t, env)
			if len(records) != 1 || records[0].Event != state.EventUnreported || records[0].Name != "n" {
				t.Errorf("records = %+v", records)
			}
		})
	}
}

func TestRunOfADocumentOverTheLimit(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		reported, script, want string
		args                   []string
	}{
		"stdout":            {reported: "true", script: "head -c 68000000 /dev/zero", want: "The output isn't sarif: it is over 64 MiB"},
		"the findings file": {script: "truncate -s 68000000 r.sarif", want: "r.sarif isn't sarif: it is over 64 MiB", args: []string{"--findings-file", "r.sarif"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", tt.reported)
			args := append([]string{"run", "--name", "big", "--findings-format", "sarif"}, tt.args...)
			res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: t.TempDir()}, append(args, "--", "sh", "-c", tt.script)...)

			wantExit(t, res, 1)

			if tt.reported == "" {
				wantContains(t, "stderr", res.Stderr, tt.want)
			} else {
				wantContains(t, "summary", onlyCheckRun(t, fake).Output.Summary, tt.want)
			}
		})
	}
}

func TestRunUnreportedPrintsAnOutputThatIsntTheDocumentButNotTheFile(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		script string
		args   []string
		stdout string
	}{
		"stdout":            {script: "echo not-sarif", stdout: "not-sarif\n"},
		"the findings file": {script: "echo not-sarif >r.sarif", args: []string{"--findings-file", "r.sarif"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			args := append([]string{"run", "--findings-format", "sarif"}, tt.args...)
			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t), Dir: t.TempDir()},
				append(args, "--", "sh", "-c", tt.script)...)

			wantExit(t, res, 1)

			if res.Stdout != tt.stdout {
				t.Errorf("stdout = %q, want %q", res.Stdout, tt.stdout)
			}
		})
	}
}

func TestRunUnreportedWarnsWhenItCantPrintTheOutput(t *testing.T) {
	t.Parallel()

	res := spec.Run(t, spec.Options{Env: spec.LocalEnv(t)}, "bash", "-c",
		`checkmuxer run --findings-format sarif -- sh -c '`+untilClosed+`; echo no' | `+closePipe+`; exit "${PIPESTATUS[0]}"`)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "could not print the output")
}

func TestRunFailsOnAFindingsFileItCantStat(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: t.TempDir()},
		"run", "--findings-format", "sarif", "--findings-file", "f/r.sarif", "--", "touch", "f")

	wantExit(t, res, 1)
	wantContains(t, "summary", onlyCheckRun(t, fake).Output.Summary, "not a directory")
}

func TestRunAnnotatesOnlyWhatCodeScanningCanShow(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		n, line, annotations int
		summary              string
	}{
		"a finding without a line": {n: 1, summary: "1 finding"},
		"more than the limit":      {n: 1001, line: 1, annotations: 1000, summary: "Only the first 1000 are annotated."},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: sarif(tt.n, tt.line), Dir: t.TempDir()},
				"run", "--findings-format", "sarif", "--", "cat")

			wantExit(t, res, 1)

			run := onlyCheckRun(t, fake)
			wantContains(t, "summary", run.Output.Summary, tt.summary)

			if len(run.Annotations) != tt.annotations {
				t.Errorf("annotations = %d, want %d", len(run.Annotations), tt.annotations)
			}
		})
	}
}

func TestRunWithoutARefUploadsNoSARIF(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("GITHUB_REF", "")
	res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: sarif(0, 0)},
		"run", "--findings-format", "sarif", "--code-scanning", "--", "cat")

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "GITHUB_REF isn't set")

	for _, r := range fake.Requests() {
		if strings.Contains(r.Path, "code-scanning") {
			t.Errorf("uploaded: %+v", r)
		}
	}
}

func TestRunWhoseWorkingDirectoryIsGoneNeitherAnnotatesNorUploads(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == "darwin" {
		t.Skip("macOS still names a working directory that was removed")
	}

	fake := spec.Fake(t)
	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: sarif(1, 1), Dir: t.TempDir()},
		"run", "--findings-format", "sarif", "--code-scanning", "--", "sh", "-c", `rmdir "$PWD"; cat`)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "could not upload the SARIF to code scanning")

	run := onlyCheckRun(t, fake)
	wantContains(t, "summary", run.Output.Summary, "They aren't annotated")

	if len(run.Annotations) != 0 {
		t.Errorf("annotations = %+v", run.Annotations)
	}
}
