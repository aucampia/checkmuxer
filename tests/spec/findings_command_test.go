package spec_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// oneFinding is a SARIF document with one finding, at src/a.go line 3.
func oneFinding() string { return sarif(sarifResult{"E1", "error", "src/a.go", "broken", 3, 3}) }

// findingsArgs runs findings on a SARIF document for the check lint.
func findingsArgs() []string { return []string{"findings", "--format", "sarif", "lint"} }

func put(t *testing.T, dir, name, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindingsWithoutReportingListsThemAndExits(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		doc    string
		exit   int
		stderr string
		stdout string
	}{
		"with findings":     {oneFinding(), 1, "src/a.go:3", ""},
		"with none":         {sarif(), 0, "", ""},
		"not the format":    {"not sarif\n", 1, "lint: stdin isn't sarif", "not sarif\n"},
		"an empty document": {"", 1, "lint: stdin isn't sarif", ""},
	} {
		for from, args := range map[string][]string{"stdin": findingsArgs(), "a file": {"findings", "--format", "sarif", "--file", "doc", "lint"}} {
			t.Run(name+" from "+from, func(t *testing.T) {
				t.Parallel()

				env := spec.LocalEnv(t)
				opts := spec.Options{Env: env, Dir: t.TempDir(), Stdin: tt.doc}
				stderr, stdout := tt.stderr, tt.stdout

				if from == "a file" {
					put(t, opts.Dir, "doc", tt.doc)
					opts.Stdin = ""
					// A file is left where it is, rather than printed.
					stderr, stdout = strings.Replace(stderr, "stdin", "the findings file doc", 1), ""
				}

				res := spec.Checkmuxer(t, opts, args...)
				wantExit(t, res, tt.exit)
				wantContains(t, "stderr", res.Stderr, stderr)

				if stderr == "" && res.Stderr != "" {
					t.Errorf("stderr = %q, want nothing", res.Stderr)
				}

				if res.Stdout != stdout {
					t.Errorf("stdout = %q, want %q", res.Stdout, stdout)
				}

				if entries, err := os.ReadDir(env["CHECKMUXER_STATE_DIR"]); err != nil || len(entries) != 0 {
					t.Errorf("state = %v, %v, want none", entries, err)
				}
			})
		}
	}
}

func TestFindingsMissingFileFails(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "findings", "--format", "sarif", "--file", "none", "lint")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "it doesn't exist")
}

func TestFindingsReadsTheVariablesOfOneCheck(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	put(t, dir, "report", oneFinding())
	env := spec.LocalEnv(t).With("CHECKMUXER_NAME", "lint", "CHECKMUXER_FINDINGS_FORMAT", "sarif",
		"CHECKMUXER_FINDINGS_FILE", "report", "CHECKMUXER_CODE_SCANNING", "true")

	// The file the variable names wins over what is piped in.
	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir, Stdin: sarif()}, "findings")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "lint: 1 finding")

	// An empty option gives stdin, and code scanning doesn't apply to gitlab.
	res = spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir, Stdin: "[]"}, "findings", "--file=", "--format", "gitlab")
	wantExit(t, res, 0)
}

func TestFindingsUsageErrorsReadNothing(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		env    []string
		args   []string
		stderr string
	}{
		"no name":                 {nil, []string{"--format", "sarif"}, "no check run name"},
		"an empty name":           {nil, []string{"--format", "sarif", ""}, "NAME is empty"},
		"no format":               {nil, []string{"lint"}, "no format"},
		"a format turned off":     {[]string{"CHECKMUXER_FINDINGS_FORMAT", "sarif"}, []string{"--format=", "lint"}, "no format"},
		"a bad format":            {[]string{"CHECKMUXER_FINDINGS_FORMAT", "xml"}, []string{"lint"}, "CHECKMUXER_FINDINGS_FORMAT"},
		"code scanning of gitlab": {nil, []string{"--format", "gitlab", "--code-scanning", "lint"}, "--code-scanning needs --format sarif"},
		"an argument too many":    {nil, []string{"--format", "sarif", "lint", "extra"}, "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t).With(tt.env...), Stdin: "not read"},
				append([]string{"findings"}, tt.args...)...)
			wantExit(t, res, 2)
			wantContains(t, "stderr", res.Stderr, tt.stderr)
			wantLacks(t, "stdout", res.Stdout, "not read")
		})
	}
}

func TestFindingsOutsideACheckMakeOneOfTheirOwn(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	env = env.With("GITHUB_STEP_SUMMARY", filepath.Join(dir, "summary"))

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir, Stdin: oneFinding()},
		"findings", "--format", "sarif", "--code-scanning", "lint")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "failure (1 finding)")
	wantLacks(t, "stderr", res.Stderr, "src/a.go:3")

	run := onlyCheckRun(t, fake)
	if run.Name != "lint" || run.Status != "completed" || run.Conclusion != "failure" ||
		run.Output.Summary != "1 finding: 1 failure." || len(run.Annotations) != 1 {
		t.Errorf("check run = %+v", run)
	}

	wantContains(t, "text", run.Output.Text, "src/a.go:3")
	wantLacks(t, "text", run.Output.Text, "The tail")

	if ups := fake.SARIFUploads(); len(ups) != 1 || !strings.Contains(string(ups[0].SARIF), `"lint/"`) {
		t.Errorf("uploads = %+v, want one under the check's name", ups)
	}

	// Another of the same name is another check run.
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir, Stdin: sarif()}, findingsArgs()...), 0)

	if runs := fake.CheckRuns(); len(runs) != 2 || runs[1].Conclusion != "success" || runs[1].Output.Summary != "No findings." {
		t.Errorf("check runs = %+v", runs)
	}

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, "finalize"), 0)

	summary, err := os.ReadFile(filepath.Join(dir, "summary"))
	if err != nil {
		t.Fatal(err)
	}

	if n := strings.Count(string(summary), "[lint]("); n != 2 {
		t.Errorf("summary = %s, want both check runs listed", summary)
	}
}

func TestFindingsOfAnUnreadableDocumentFailACheckOfTheirOwn(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: "boom\n"}, findingsArgs()...)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "stdin isn't sarif")
	wantLacks(t, "stdout", res.Stdout, "boom")

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || !strings.HasPrefix(run.Output.Summary, "Stdin isn't sarif") {
		t.Errorf("check run = %+v", run)
	}

	wantContains(t, "text", run.Output.Text, "boom")
}

func TestFindingsInACommandThatRunWrapsMakeAnotherCheckRun(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--",
		"sh", "-c", `echo '[]' | checkmuxer findings --format gitlab lint`)
	wantExit(t, res, 0)

	if runs := fake.CheckRuns(); len(runs) != 2 {
		t.Errorf("check runs = %+v, want two", runs)
	}
}

func TestFindingsMakeNoCheckRunWhileTheNameIsOpenInAnotherScope(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env.With("CHECKMUXER_SCOPE", "one")}, "begin", "lint"), 0)

	res := spec.Checkmuxer(t, spec.Options{Env: env.With("CHECKMUXER_SCOPE", "two"), Stdin: oneFinding()}, findingsArgs()...)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "CHECKMUXER_SCOPE", "src/a.go:3")

	if run := onlyCheckRun(t, fake); run.Status != "in_progress" {
		t.Errorf("check run = %+v, want only the open one", run)
	}
}

func TestFindingsMakeNoCheckRunAfterABeginThatCouldntReport(t *testing.T) {
	t.Parallel()

	// What makes the begin, and it alone, unable to report.
	for name, begin := range map[string][]string{
		"without a credential": {"GITHUB_TOKEN", "", "CHECKMUXER_APP_CLIENT_ID", "Iv1", "CHECKMUXER_APP_PRIVATE_KEY", "not a key"},
		"without a check run":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			if begin == nil {
				refuse := refuseCheckRuns(nil)
				refuse.Times = 1
				fake.Fail(refuse)
			}

			// Each call here is a session of its own.
			env := spec.ActionsEnv(t, fake).With("CHECKMUXER_SCOPE", "job")
			wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env.With(begin...)}, "begin", "lint"), 0)
			wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env.With(begin...)}, "end", "lint", "0"), 0)

			res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: oneFinding()}, findingsArgs()...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "couldn't report", "src/a.go:3")

			if runs := fake.CheckRuns(); len(runs) != 0 {
				t.Errorf("check runs = %+v, want none", runs)
			}
		})
	}
}

func TestFindingsExitByThemWhenTheCheckRunCantBeCreated(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		doc  string
		exit int
	}{"with findings": {oneFinding(), 1}, "without": {sarif(), 0}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			fake.Fail(refuseCheckRuns(nil))

			res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: tt.doc}, findingsArgs()...)
			wantExit(t, res, tt.exit)
			wantContains(t, "stderr", res.Stderr, "could not create the check run", "lint: ")
		})
	}
}

func TestFindingsAloneCutTheListOfLongFindingsToFitGitHub(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake), Stdin: longFindings()}, findingsArgs()...), 1)

	wantContains(t, "text", onlyCheckRun(t, fake).Output.Text, "- and 36 more")
}

func TestFindingsAloneNameTheirCheckInTheNamespace(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	// A check of the name in another namespace takes nothing.
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, "begin", "lint"), 0)

	spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir, Stdin: sarif()},
		"findings", "--namespace", "linux", "--format", "sarif", "--code-scanning", "lint")

	wantCheckRuns(t, fake, "lint", "linux/lint")
	wantCategories(t, fake, "linux/lint/")
}
