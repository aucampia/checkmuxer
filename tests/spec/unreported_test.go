package spec_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// cleanSARIF is a document without findings.
const cleanSARIF = `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"t"}},"results":[]}]}`

// reportingCommand is a call of a command that reports, of the check lint,
// and what it does where it doesn't report.
type reportingCommand struct {
	name  string
	args  []string
	stdin string
	// stdout and stderr are the command's own, reporting or not.
	stdout, stderr string
	// warns says a job that can't report is warned of by it.
	warns bool
	// label is what its messages call the check.
	label string
}

func reportingCommands() []reportingCommand {
	return []reportingCommand{
		{
			name: "run", args: []string{"--name", "lint", "--", "sh", "-c", "echo out; echo err >&2"},
			stdout: "out\n", stderr: "err\n", warns: true, label: "lint",
		},
		{name: "begin", args: []string{"lint"}, warns: true, label: "lint"},
		{name: "tee", args: []string{"lint"}, stdin: "piped\n", stdout: "piped\n", label: "lint"},
		{name: "fifo", args: []string{"lint", "stdout"}, stdout: "/dev/stdout\n", label: "lint"},
		{name: "end", args: []string{"lint", "0"}, label: "lint"},
		{name: "findings", args: []string{"--format", "sarif", "lint"}, stdin: cleanSARIF, warns: true, label: "lint"},
		{name: "finalize", label: "finalize"},
	}
}

// place is an environment and options with which checkmuxer doesn't report.
type unreportedPlace struct {
	name   string
	env    []string
	args   []string
	reason string
	// job says checkmuxer is expected to report there.
	job bool
	// warnings are those of a setting it can't use.
	warnings string
}

func unreportedPlaces() []unreportedPlace {
	off := "reporting is turned off"

	return []unreportedPlace{
		{name: "outside GitHub Actions", env: []string{"GITHUB_ACTIONS", ""}, reason: "not in GitHub Actions"},
		{
			name: "outside GitHub Actions with reporting off",
			env:  []string{"GITHUB_ACTIONS", "", "CHECKMUXER_REPORT", "false"}, reason: "not in GitHub Actions",
		},
		{name: "a job with --no-report", args: []string{"--no-report"}, reason: off},
		{name: "a job with CHECKMUXER_REPORT=false", env: []string{"CHECKMUXER_REPORT", "false"}, reason: off},
		{
			name: "a job without a repository", env: []string{"GITHUB_REPOSITORY", ""},
			reason: "GITHUB_REPOSITORY isn't set", job: true,
		},
		{
			name: "a job with a bad repository", env: []string{"GITHUB_REPOSITORY", "octo"},
			reason: "GITHUB_REPOSITORY isn't OWNER/NAME", job: true,
			warnings: "::warning::[checkmuxer] GITHUB_REPOSITORY \"octo\" isn't OWNER/NAME; reporting is off\n",
		},
		{
			name: "a job without a head sha", env: []string{"CHECKMUXER_HEAD_SHA", ""},
			reason: "CHECKMUXER_HEAD_SHA isn't set", job: true,
		},
		{
			name: "a job with a short head sha", env: []string{"CHECKMUXER_HEAD_SHA", "0123abc"},
			reason: "CHECKMUXER_HEAD_SHA isn't a SHA-1", job: true,
			warnings: "reporting is off\n",
		},
		{
			name: "a job without a token", env: []string{"GITHUB_TOKEN", ""},
			reason: "no token is set", job: true,
		},
		{
			name: "a job without a head sha or a token", env: []string{"CHECKMUXER_HEAD_SHA", "", "GITHUB_TOKEN", ""},
			reason: "CHECKMUXER_HEAD_SHA isn't set; no token is set", job: true,
		},
	}
}

// reasonLines are the lines of stderr that say why a check isn't reported,
// and the rest of it without result lines and warnings of settings.
func reasonLines(stderr string) (reasons []string, rest string, results int) {
	var other []string

	for line := range strings.Lines(spec.Plain(stderr)) {
		switch text := strings.TrimSuffix(line, "\n"); {
		case strings.Contains(text, ": not reported: "):
			reasons = append(reasons, text)
		case spec.IsResultLine(text):
			results++
		case strings.HasSuffix(text, "reporting is off"):
		default:
			other = append(other, line)
		}
	}

	return reasons, strings.Join(other, ""), results
}

func TestCommandsThatDontReportSayWhyOnStderr(t *testing.T) {
	t.Parallel()

	for _, place := range unreportedPlaces() {
		for _, c := range reportingCommands() {
			for _, verbose := range []bool{false, true} {
				name := place.name + "/" + c.name
				args := append([]string{c.name}, place.args...)

				if verbose {
					name += " --verbose"
					args = append(args, "--verbose")
				}

				t.Run(name, func(t *testing.T) {
					t.Parallel()

					fake := spec.Fake(t)
					env := spec.ActionsEnv(t, fake).With(place.env...)
					res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: c.stdin}, append(args, c.args...)...)

					if res.ExitCode != 0 || res.Stdout != c.stdout {
						t.Errorf("exit code = %d, stdout = %q, want 0 and %q", res.ExitCode, res.Stdout, c.stdout)
					}

					var want []string

					switch {
					case place.job && c.warns:
						want = []string{"::warning::[checkmuxer] " + c.label + ": not reported: " + place.reason}
					case verbose && env["GITHUB_ACTIONS"] == "true":
						want = []string{"::notice::[checkmuxer] " + c.label + ": not reported: " + place.reason}
					case verbose:
						want = []string{"checkmuxer: notice: " + c.label + ": not reported: " + place.reason}
					}

					reasons, rest, results := reasonLines(res.Stderr)
					if !slices.Equal(reasons, want) {
						t.Errorf("reasons = %q, want %q\nstderr: %s", reasons, want, res.Stderr)
					}

					// What a job is there to show, and what --verbose asks for.
					said := place.job || verbose

					wantRest := c.stderr
					if c.name == "findings" && said {
						wantRest += "lint: No findings.\n"
					}

					if rest != wantRest {
						t.Errorf("rest of stderr = %q, want %q", rest, wantRest)
					}

					wantResults := 0
					if c.name == "run" && said {
						wantResults = 1
					}

					if results != wantResults {
						t.Errorf("result lines = %d, want %d\nstderr: %s", results, wantResults, res.Stderr)
					}

					if !strings.Contains(res.Stderr, place.warnings) {
						t.Errorf("stderr = %q, want the warning %q", res.Stderr, place.warnings)
					}

					if reqs := fake.Requests(); len(reqs) != 0 {
						t.Errorf("API requests = %d, want none", len(reqs))
					}

					if files := spec.StateFiles(t, env); len(files) != 0 {
						t.Errorf("state files = %v, want none", files)
					}
				})
			}
		}
	}
}

func TestAJobThatReportsGivesNoReason(t *testing.T) {
	t.Parallel()

	for _, options := range [][]string{nil, {"--verbose"}, {"--report"}, {"--no-report", "--report"}} {
		t.Run(strings.Join(options, " "), func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake)
			// An option wins over its variable.
			if slices.Contains(options, "--report") {
				env = env.With("CHECKMUXER_REPORT", "false")
			}

			for _, c := range reportingCommands() {
				args := append(append([]string{c.name}, options...), c.args...)
				if c.name == "fifo" {
					// Its check has no FIFOs, which it warns of.
					continue
				}

				res := spec.Checkmuxer(t, spec.Options{Env: env, Stdin: c.stdin}, args...)
				if res.ExitCode != 0 || strings.Contains(res.Stdout+res.Stderr, "not reported") {
					t.Errorf("%s: %+v, want no reason", c.name, res)
				}
			}

			// run's, the one of begin to end, and that of findings in it.
			if runs := fake.CheckRuns(); len(runs) != 2 {
				t.Errorf("check runs = %+v, want two", runs)
			}
		})
	}
}

func TestBadReportingVariablesAreWarnedOfAndLeftOut(t *testing.T) {
	t.Parallel()

	for _, variable := range []string{"CHECKMUXER_REPORT", "CHECKMUXER_VERBOSE"} {
		t.Run(variable, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env := spec.ActionsEnv(t, fake).With(variable, "maybe")
			res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "true")

			if res.ExitCode != 0 || !strings.Contains(res.Stderr, "::warning::[checkmuxer] "+variable) {
				t.Errorf("result = %+v, want a warning of %s", res, variable)
			}

			onlyCheckRun(t, fake)
		})
	}
}

func TestEvalWithoutReportingOnlyPassesTheOptionsOn(t *testing.T) {
	t.Parallel()

	for option, export := range map[string]string{
		"--verbose":   "export CHECKMUXER_VERBOSE='true'\n",
		"--no-report": "export CHECKMUXER_REPORT='false'\n",
	} {
		t.Run(option, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "begin", "--eval", option, "lint")
			if res.ExitCode != 0 || res.Stdout != export {
				t.Errorf("result = %+v, want %q on stdout", res, export)
			}
		})
	}
}

func TestTeeOutsideActionsIsQuietAboutAClosedStdout(t *testing.T) {
	t.Parallel()

	res := spec.Shell(t, spec.Options{Env: spec.LocalEnv(t)}, "yes | checkmuxer tee lint | head -n 1")
	if res.ExitCode != 0 || res.Stdout != "y\n" || res.Stderr != "" {
		t.Errorf("result = %+v, want only the first line", res)
	}
}

func TestFakeRunReportsAfreshWithThePersonsSettings(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_REPORT", "false", "CHECKMUXER_VERBOSE", "true")
	res := spec.GitHubFake(t, spec.Options{Env: env}, "run", "--no-report", "-q", "--",
		"sh", "-c", `echo "${CHECKMUXER_REPORT-unset} ${CHECKMUXER_VERBOSE-unset}"`)

	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "unset true\n") {
		t.Errorf("result = %+v, want CHECKMUXER_REPORT unset and CHECKMUXER_VERBOSE kept", res)
	}
}

func TestAnEvalCheckEndsWhereALaterBeginTurnsReportingOff(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, before, outer, inner, want string }{
		{name: "alone", want: "outer"},
		{name: "a later namespace", inner: "--namespace b", want: "outer"},
		{name: "another namespace", outer: "--namespace 'a b'", inner: "--namespace b --namespace-separator :", want: "a b/outer"},
		{name: "a namespace from the variable", before: "export CHECKMUXER_NAMESPACE=a;", inner: "--namespace b", want: "a/outer"},
		{name: "a later state directory", inner: "--state-dir other", want: "outer"},
		{name: "another state directory", outer: `--state-dir "it's"`, inner: "--state-dir other", want: "outer"},
		{name: "traps of the script", before: "trap : EXIT INT;", outer: "--namespace 'a b'", inner: "--namespace b --state-dir other", want: "a b/outer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			script := tt.before + `eval "$(checkmuxer begin --eval ` + tt.outer + ` outer)"; ` +
				`eval "$(checkmuxer begin --eval --no-report ` + tt.inner + ` inner)"`

			res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: t.TempDir()}, "bash", "-ec", script)
			if res.ExitCode != 0 {
				t.Fatalf("result = %+v", res)
			}

			if run := onlyCheckRun(t, fake); run.Name != tt.want || run.Conclusion != "success" {
				t.Errorf("check run = %+v, want %s to have succeeded: %+v", run, tt.want, res)
			}
		})
	}
}

func TestTheLastOfAPairOfReportingOptionsWins(t *testing.T) {
	t.Parallel()

	const off = "not reported: reporting is turned off"

	for _, tt := range []struct {
		name string
		env  []string
		args []string
		says bool
	}{
		{name: "--no-report last", args: []string{"--verbose", "--report", "--no-report"}, says: true},
		{name: "--no-verbose last", args: []string{"--no-report", "--verbose", "--no-verbose"}},
		{name: "--verbose last", args: []string{"--no-report", "--no-verbose", "--verbose"}, says: true},
		{name: "--no-verbose over the variable", env: []string{"CHECKMUXER_VERBOSE", "true"}, args: []string{"--no-report", "--no-verbose"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			args := append(append([]string{"run"}, tt.args...), "--", "true")

			res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake).With(tt.env...)}, args...)
			if res.ExitCode != 0 || strings.Contains(res.Stderr, off) != tt.says || !tt.says && res.Stderr != "" {
				t.Errorf("result = %+v, want the reason: %t", res, tt.says)
			}

			if runs := fake.CheckRuns(); len(runs) != 0 {
				t.Errorf("check runs = %+v, want none", runs)
			}
		})
	}
}

func TestReportDoesNotReportOutsideActions(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "run", "--report", "--", "true")
	if res.ExitCode != 0 || res.Stdout+res.Stderr != "" {
		t.Errorf("result = %+v, want nothing said", res)
	}
}

// The command a refused begin names to end the open check does so, also where
// a begin in between turned reporting off.
func TestTheCommandToEndACheckSoonerEndsItWithReportingOff(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, outer, inner, want string }{
		{name: "alone", want: "outer"},
		{name: "another namespace", outer: "--namespace a", inner: "--namespace b", want: "a/outer"},
		{name: "another state directory", outer: "--state-dir one", inner: "--state-dir two", want: "outer"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: t.TempDir()}, "bash", "-c",
				`eval "$(checkmuxer begin --eval `+tt.outer+` outer)"
eval "$(checkmuxer begin --eval --no-report `+tt.inner+` inner)"
eval "$(checkmuxer begin --eval --report `+tt.outer+` third 2>said)" || :
said="$(head -n 1 said)"
echo "$said"
(exit 0)
eval "${said##*sooner, run: }"`)

			if res.ExitCode != 0 || !strings.Contains(res.Stdout, "sooner, run: ") {
				t.Fatalf("result = %+v, want the third begin refused with a command", res)
			}

			if run := onlyCheckRun(t, fake); run.Name != tt.want || run.Conclusion != "success" {
				t.Errorf("check run = %+v, want %s to have succeeded: %+v", run, tt.want, res)
			}
		})
	}
}
