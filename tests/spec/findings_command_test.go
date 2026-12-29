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
		"with none":         {sarif(), 0, "lint: No findings.", ""},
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
	env := spec.LocalEnv(t).With("CHECKMUXER_RUN_NAME", "lint", "CHECKMUXER_RUN_FINDINGS_FORMAT", "sarif",
		"CHECKMUXER_RUN_FINDINGS_FILE", "report", "CHECKMUXER_RUN_CODE_SCANNING", "true")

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
		"a format turned off":     {[]string{"CHECKMUXER_RUN_FINDINGS_FORMAT", "sarif"}, []string{"--format=", "lint"}, "no format"},
		"a bad format":            {[]string{"CHECKMUXER_RUN_FINDINGS_FORMAT", "xml"}, []string{"lint"}, "CHECKMUXER_RUN_FINDINGS_FORMAT"},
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
