package spec_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

const (
	red    = "\x1b[31m"
	yellow = "\x1b[33m"
	green  = "\x1b[32m"
	cyan   = "\x1b[36m"
)

func hasColour(s string) bool { return strings.Contains(s, "\x1b[") }

// A value CHECKMUXER_DRY_RUN can't be read as, so checkmuxer warns.
const badDryRun = "maybe"

func TestColourChoosesWhenToColour(t *testing.T) {
	t.Parallel()

	local := spec.LocalEnv(t).With("CHECKMUXER_DRY_RUN", badDryRun)

	for _, tt := range []struct {
		name   string
		env    spec.Env
		args   []string
		colour bool
	}{
		{"auto, not a terminal", local, nil, false},
		{"always", local, []string{"--color", "always"}, true},
		{"never", local, []string{"--color", "never"}, false},
		{"NO_COLOR", local.With("NO_COLOR", "1"), nil, false},
		{"NO_COLOR, under Actions", local.With("NO_COLOR", "1", "GITHUB_ACTIONS", "true"), nil, false},
		{"NO_COLOR, but always", local.With("NO_COLOR", "1"), []string{"--color=always"}, true},
		{"FORCE_COLOR", local.With("FORCE_COLOR", "1"), nil, true},
		{"FORCE_COLOR=0", local.With("FORCE_COLOR", "0"), nil, false},
		{"FORCE_COLOR, but never", local.With("FORCE_COLOR", "1"), []string{"--color", "never"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: tt.env}, append(tt.args, "run", "--name", "lint", "--", "true")...)
			if res.ExitCode != 0 {
				t.Fatalf("result = %+v", res)
			}

			if !strings.Contains(spec.Plain(res.Stderr), "CHECKMUXER_DRY_RUN") {
				t.Fatalf("stderr = %q, want a warning", res.Stderr)
			}

			if hasColour(res.Stderr) != tt.colour {
				t.Errorf("stderr = %q, want colour: %v", res.Stderr, tt.colour)
			}

			if tt.colour && !strings.Contains(res.Stderr, yellow+"warning") {
				t.Errorf("stderr = %q, want the warning's level in yellow", res.Stderr)
			}
		})
	}
}

func TestColourUnderActionsLeavesWorkflowCommandsPlain(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_DRY_RUN", badDryRun)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")

	var commands, results []string

	for line := range strings.SplitSeq(strings.TrimSuffix(res.Stderr, "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "::"):
			commands = append(commands, line)
		case spec.IsResultLine(line):
			results = append(results, line)
		}
	}

	if len(commands) == 0 || !strings.HasPrefix(commands[0], "::warning::") {
		t.Fatalf("stderr = %q, want a ::warning:: workflow command", res.Stderr)
	}

	for _, c := range commands {
		if hasColour(c) {
			t.Errorf("workflow command = %q, want it without colour", c)
		}
	}

	if len(results) != 1 || !strings.Contains(results[0], green+"success") {
		t.Errorf("result lines = %q, want one, with success in green", results)
	}
}

func TestColourResultLines(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Shell(t, spec.Options{Env: env}, `
checkmuxer run --name passes -- true
checkmuxer run --name fails -- sh -c 'exit 3'
checkmuxer begin docs
checkmuxer end docs 2
checkmuxer begin left-open
checkmuxer finalize
true`)

	var results []string

	for line := range strings.SplitSeq(res.Stderr, "\n") {
		if spec.IsResultLine(line) {
			results = append(results, spec.Plain(line))
		}
	}

	want := []*regexp.Regexp{
		regexp.MustCompile(`^checkmuxer: ✅ passes: success in \S+$`),
		regexp.MustCompile(`^checkmuxer: ❌ fails: failure \(exit code 3\) in \S+$`),
		regexp.MustCompile(`^checkmuxer: ❌ docs: failure \(exit code 2\) in \S+$`),
		regexp.MustCompile(`^checkmuxer: 🚫 left-open: cancelled \(by finalize, as the job ended\) in \S+$`),
	}
	if len(results) != len(want) {
		t.Fatalf("result lines = %q, want %d of them: %s", results, len(want), res.Stderr)
	}

	for i, re := range want {
		if !re.MatchString(results[i]) {
			t.Errorf("result line %d = %q, want it to match %s", i, results[i], re)
		}
	}

	if !strings.Contains(res.Stderr, red+"failure (exit code 3)") {
		t.Errorf("stderr = %q, want a failure in red", res.Stderr)
	}
}

func TestColourLeavesTheCommandsOutputAlone(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t)
	script := `printf 'plain\n\033[35mits own colour\033[0m\n'; printf 'err\n' >&2`

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "--color", "always", "run", "--name", "lint", "--", "sh", "-c", script)

	if res.Stdout != "plain\n\x1b[35mits own colour\x1b[0m\n" || !strings.HasPrefix(res.Stderr, "err\n") {
		t.Errorf("result = %+v, want the command's output byte for byte", res)
	}
}

func TestColourFindings(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t)
	doc := sarif(
		sarifResult{"E1", "error", "src/a.go", "broken", 3, 3},
		sarifResult{"W1", "warning", "src/b.go", "iffy", 4, 4},
	)

	args := append([]string{"--color", "always", "run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, doc, 0)...)
	res := spec.Checkmuxer(t, spec.Options{Env: env}, args...)

	for _, want := range []string{red + "failure", yellow + "warning", cyan + "src/a.go:3"} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("stderr = %q, want %q", res.Stderr, want)
		}
	}
}

func TestColourGitHubFakeLogButNotItsReport(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("FORCE_COLOR", "1")
	report := t.TempDir() + "/report.md"
	script := `checkmuxer run --name lint -- true
		GITHUB_TOKEN=ghs_wrong checkmuxer run --name other -- true`

	res := spec.GitHubFake(t, spec.Options{Env: env, Timeout: 60 * time.Second},
		"run", "--report", report, "--fail", "POST check-runs 502 x1", "--", "sh", "-c", script)

	for _, want := range []string{
		"502" + "\x1b[0m " + red + "(--fail)",
		green + "201",
		yellow + "401",
	} {
		if !strings.Contains(res.Stderr, want) {
			t.Errorf("stderr = %q, want %q", res.Stderr, want)
		}
	}

	if body, err := os.ReadFile(report); err != nil || hasColour(string(body)) {
		t.Errorf("report = %q, %v, want it written, without colour", body, err)
	}
}

func TestColourGitHubAppSetup(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{})
	env := spec.LocalEnv(t).With(
		"FORCE_COLOR", "1",
		"GITHUB_API_URL", fake.URL(),
		"GITHUB_SERVER_URL", "https://github.example",
		"XDG_CONFIG_HOME", t.TempDir(),
	)

	proc := spec.StartCheckmuxer(t, spec.Options{Env: env}, "github", "app", "setup", "--no-browser")
	proc.WaitForStderr(t, regexp.MustCompile(`Open \x1b\[36mhttp://127\.0\.0\.1:\d+/\x1b\[0m `))
	proc.KillSession()
}
