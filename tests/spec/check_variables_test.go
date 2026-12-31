package spec_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// sarifFinding is a SARIF document with one finding.
const sarifFinding = `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"t"}},"results":[{"ruleId":"R1","level":"error","message":{"text":"bad"}}]}]}`

func allCheckVariables() []string {
	return []string{
		"CHECKMUXER_NAME", "given",
		"CHECKMUXER_FINDINGS_FORMAT", "sarif",
		"CHECKMUXER_FINDINGS_FILE", "report.sarif",
		"CHECKMUXER_CODE_SCANNING", "true",
	}
}

// printCheckVariables prints those of allCheckVariables that are set, or none.
func printCheckVariables() string {
	var names []string

	variables := allCheckVariables()
	for i := 0; i < len(variables); i += 2 {
		names = append(names, variables[i])
	}

	return "env | grep -E '^(" + strings.Join(names, "|") + ")=' || echo none"
}

func TestTheVariablesOfOneCheckStandInForRunsOptions(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	work := t.TempDir()
	env := spec.ActionsEnv(t, fake).With(allCheckVariables()...)

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: work},
		"run", "--", "sh", "-c", `printf '%s' "$1" >report.sarif`, "sh", sarifFinding)
	wantExit(t, res, 1)

	run := onlyCheckRun(t, fake)
	if run.Name != "given" || run.Conclusion != "failure" || !strings.Contains(run.Output.Summary, "1 finding") {
		t.Errorf("check run = %+v", run)
	}

	if uploads := fake.SARIFUploads(); len(uploads) != 1 {
		t.Errorf("uploads = %d, want 1", len(uploads))
	}
}

func TestTheOptionsWinOverTheVariablesOfOneCheck(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With(allCheckVariables()...)

	// The empty format turns the variable off, so the file and code
	// scanning variables don't apply either.
	res := spec.Checkmuxer(t, spec.Options{Env: env},
		"run", "--name", "lint", "--findings-format=", "--", "true")
	wantExit(t, res, 0)

	if run := onlyCheckRun(t, fake); run.Name != "lint" || run.Conclusion != "success" {
		t.Errorf("check run = %+v", run)
	}
}

func TestAVariableThatDoesNotApplyToTheFormatIsIgnored(t *testing.T) {
	t.Parallel()

	for name, set := range map[string][]string{
		"a findings file without a format": {"CHECKMUXER_FINDINGS_FILE", "report"},
		"code scanning without a format":   {"CHECKMUXER_CODE_SCANNING", "true"},
		"code scanning with gitlab":        {"CHECKMUXER_CODE_SCANNING", "true", "CHECKMUXER_FINDINGS_FORMAT", "gitlab"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(set...)

			wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "echo", "[]"), 0)

			if uploads := fake.SARIFUploads(); len(uploads) != 0 {
				t.Errorf("uploads = %d, want none", len(uploads))
			}
		})
	}
}

func TestABadVariableOfOneCheckIsAUsageError(t *testing.T) {
	t.Parallel()

	for variable, value := range map[string]string{
		"CHECKMUXER_FINDINGS_FORMAT": "SARIF",
		"CHECKMUXER_CODE_SCANNING":   "2",
	} {
		t.Run(variable, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(variable, value)

			res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "echo", "ran")
			wantExit(t, res, 2)
			wantContains(t, "stderr", res.Stderr, variable)
			wantLacks(t, "stdout", res.Stdout, "ran")
		})
	}
}

func TestRunRemovesTheVariablesOfOneCheckFromItsCommand(t *testing.T) {
	t.Parallel()

	for name, reporting := range map[string]string{"reported": "true", "unreported": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", reporting).With("CHECKMUXER_NAME", "outer")

			res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "sh", "-c", printCheckVariables())
			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "none\n")
		})
	}
}

func TestBeginEvalUnsetsTheVariablesOfOneCheck(t *testing.T) {
	t.Parallel()

	for name, reporting := range map[string]string{"reported": "true", "unreported": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("GITHUB_ACTIONS", reporting).With(allCheckVariables()...)

			res := spec.Shell(t, spec.Options{Env: env, Dir: t.TempDir()},
				`eval "$(checkmuxer begin --fifo --eval docs)"; `+printCheckVariables())
			wantExit(t, res, 0)

			// Under Actions the script's output reaches the job log through
			// the collector.
			wantContains(t, "output", res.Stdout+res.Stderr, "none\n")
		})
	}
}

func TestBeginEvalPrintsNoUnsetWithoutTheVariables(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "begin", "--fifo", "--eval", "docs")
	wantExit(t, res, 0)

	if res.Stdout != "" {
		t.Errorf("stdout = %q, want nothing", res.Stdout)
	}
}

func TestTheFakesCommandGetsNoVariablesOfOneCheck(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With(allCheckVariables()...).With("TMPDIR", t.TempDir())
	out := filepath.Join(t.TempDir(), "env")

	res := spec.Checkmuxer(t, spec.Options{Env: env},
		"github", "fake", "run", "--no-finalize", "--no-report", "--", "sh", "-c", "env >"+out)
	wantExit(t, res, 0)

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	variables := allCheckVariables()
	for i := 0; i < len(variables); i += 2 {
		wantLacks(t, "environment", string(got), variables[i]+"=")
	}
}

func TestNameMayBeLeftToTheVariable(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAME", "docs")

	res := spec.Shell(t, spec.Options{Env: env}, `set -e
		checkmuxer begin --fifo
		echo piped | checkmuxer tee
		echo redirected >>"$(checkmuxer fifo stdout)"
		checkmuxer end 0`)
	wantExit(t, res, 0)

	run := onlyCheckRun(t, fake)
	if run.Name != "docs" || run.Conclusion != "success" ||
		!strings.Contains(run.Output.Text, "piped") || !strings.Contains(run.Output.Text, "redirected") {
		t.Errorf("check run = %+v", run)
	}
}

func TestANameGivenWinsOverTheVariable(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAME", "other")

	wantExit(t, spec.Shell(t, spec.Options{Env: env}, `set -e; checkmuxer begin docs; checkmuxer end docs 0`), 0)

	if run := onlyCheckRun(t, fake); run.Name != "docs" || run.Status != "completed" {
		t.Errorf("check run = %+v", run)
	}
}

func TestBeginEvalEndsTheCheckTheVariableNamed(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAME", "docs")

	wantExit(t, spec.Shell(t, spec.Options{Env: env}, `eval "$(checkmuxer begin --fifo --eval)"; echo built`), 0)

	if run := onlyCheckRun(t, fake); run.Name != "docs" || run.Status != "completed" || !strings.Contains(run.Output.Text, "built") {
		t.Errorf("check run = %+v", run)
	}
}

func TestACheckCommandWithoutANameIsAUsageError(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"begin"},
		{"tee"},
		{"fifo", "stdout"},
		{"end", "0"},
		// One argument to end is the exit code, and to fifo the stream.
		{"end", "docs"},
		{"fifo", "docs"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, args...)
			wantExit(t, res, 2)
			wantContains(t, "stderr", res.Stderr, "CHECKMUXER_NAME")
		})
	}
}

func TestEndAndFifoRefuseTheWrongNumberOfArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"end"},
		{"end", "docs", "0", "extra"},
		{"fifo"},
		{"fifo", "docs", "stdin"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			env := spec.LocalEnv(t).With("CHECKMUXER_NAME", "docs")
			wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, args...), 2)
		})
	}
}

func TestHelpShowsNameAsOptional(t *testing.T) {
	t.Parallel()

	for command, usage := range map[string]string{
		"begin": "checkmuxer begin [<name>]",
		"tee":   "checkmuxer tee [<name>]",
		"fifo":  "checkmuxer fifo [<name>] <stream>",
		"end":   "checkmuxer end [<name>] <exit-code>",
	} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, command, "--help")
			wantContains(t, "stdout", res.Stdout, usage)
		})
	}
}

func TestFlagsMayComeBetweenTheArgumentsOfEndAndFifo(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `set -e
		checkmuxer begin --fifo docs
		echo built >>"$(checkmuxer fifo docs --color=never stdout)"
		checkmuxer end docs --color=never 0`)
	wantExit(t, res, 0)

	if run := onlyCheckRun(t, fake); run.Status != "completed" || !strings.Contains(run.Output.Text, "built") {
		t.Errorf("check run = %+v", run)
	}

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "end", "docs", "--", "0"), 0)
}

func TestAnEmptyNameIsNotLeftToTheVariable(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"begin", ""},
		{"tee", " "},
		{"fifo", "", "stdout"},
		{"end", "", "0"},
	} {
		t.Run(strings.Join(args, ","), func(t *testing.T) {
			t.Parallel()

			env := spec.LocalEnv(t).With("CHECKMUXER_NAME", "docs")

			res := spec.Checkmuxer(t, spec.Options{Env: env}, args...)
			wantExit(t, res, 2)
			wantContains(t, "stderr", res.Stderr, "NAME is empty")
		})
	}
}

func TestTeeWithoutANameStillPassesItsInputOn(t *testing.T) {
	t.Parallel()

	for name, reporting := range map[string]string{"reported": "true", "unreported": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := spec.ActionsEnv(t, spec.Fake(t)).With("GITHUB_ACTIONS", reporting)

			res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: "built\n"}, "tee")
			wantExit(t, res, 2)
			wantContains(t, "stdout", res.Stdout, "built\n")
		})
	}
}

func TestALoneArgumentToEndThatIsNotAnExitCodeIsAUsageError(t *testing.T) {
	t.Parallel()

	for _, arg := range []string{"docs", ""} {
		t.Run(arg, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAME", "lint")
			wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "begin"), 0)

			res := spec.Checkmuxer(t, spec.Options{Env: env}, "end", arg)
			wantExit(t, res, 2)
			wantContains(t, "stderr", res.Stderr, "isn't a number")

			if run := onlyCheckRun(t, fake); run.Status == "completed" {
				t.Errorf("check run = %+v, want it left open", run)
			}
		})
	}
}

func TestBeginEvalWithoutANameStopsTheScript(t *testing.T) {
	t.Parallel()

	for name, reporting := range map[string]string{"reported": "true", "unreported": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := spec.ActionsEnv(t, spec.Fake(t)).With("GITHUB_ACTIONS", reporting)

			res := spec.Shell(t, spec.Options{Env: env}, `set -e; eval "$(checkmuxer begin --fifo --eval)"; echo went on`)
			if res.ExitCode == 0 {
				t.Errorf("exit code = 0, stderr = %s", res.Stderr)
			}

			wantLacks(t, "stdout", res.Stdout, "went on")
		})
	}
}

func TestBeginEvalEndsACheckWhoseNameStartsWithADash(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAME", "-x")

	res := spec.Shell(t, spec.Options{Env: env}, `eval "$(checkmuxer begin --fifo --eval)"; echo built`)
	wantExit(t, res, 0)

	if run := onlyCheckRun(t, fake); run.Name != "-x" || run.Status != "completed" {
		t.Errorf("check run = %+v, stderr = %s", run, res.Stderr)
	}
}

func TestARefusedBeginEvalStopsTheScript(t *testing.T) {
	t.Parallel()

	for _, args := range []string{
		"--fifo --eval --job-log auto docs",
		"--eval docs",
		"--fifo --eval --unknown docs",
	} {
		t.Run(args, func(t *testing.T) {
			t.Parallel()

			env := spec.ActionsEnv(t, spec.Fake(t))

			res := spec.Shell(t, spec.Options{Env: env}, `set -e; eval "$(checkmuxer begin `+args+`)"; echo went on`)
			if res.ExitCode == 0 {
				t.Errorf("exit code = 0, stderr = %s", res.Stderr)
			}

			wantLacks(t, "stdout", res.Stdout, "went on")
		})
	}
}

func TestALoneArgumentToFifoThatIsNotAStreamSaysItIsTheStream(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_NAME", "lint")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "fifo", "docs")
	wantExit(t, res, 2)
	wantContains(t, "stderr", res.Stderr, "one argument alone is the stream")
}
