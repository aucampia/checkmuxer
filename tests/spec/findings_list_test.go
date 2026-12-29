package spec_test

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// GitHub refuses a check run whose text is over this many characters.
const githubTextLimit = 65_535

// longFindings is a SARIF document of 50 findings, each of which takes
// 2,000 bytes to list.
func longFindings() string {
	results := make([]sarifResult, 50)
	for i := range results {
		results[i] = sarifResult{fmt.Sprintf("E%d", i), "error", "a.go", strings.Repeat("long ", 400), 1, 1}
	}

	return sarif(results...)
}

func TestRunCutsTheListOfLongFindingsToFitGitHub(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	args := append([]string{"run", "--findings-format", "sarif", "--findings-file", "lint.sarif", "--name", "lint", "--"},
		writing(t, longFindings(), "lint.sarif", 0)...)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...), 1)

	run := onlyCheckRun(t, fake)
	if n := utf8.RuneCountInString(run.Output.Text); n > githubTextLimit {
		t.Errorf("text is %d characters, over GitHub's limit", n)
	}

	wantContains(t, "summary", run.Output.Summary, "50 findings")
	// 14 of them fit 30,000 bytes.
	wantContains(t, "text", run.Output.Text, "`E13`", "- and 36 more\n", "The tail of the output:", "stderr from the tool")
	wantLacks(t, "text", run.Output.Text, "`E14`")
}

func TestOneHugeMessageDoesntHideTheList(t *testing.T) {
	t.Parallel()

	doc := sarif(sarifResult{"E1", "error", "a.go", strings.Repeat("x", 40_000), 1, 1}, sarifResult{"E2", "error", "a.go", "short", 2, 1})
	_, fake := inCheck(t, `checkmuxer begin lint
		printf %s '`+doc+`' >huge.sarif
		checkmuxer findings --format sarif --file huge.sarif lint
		checkmuxer end lint 0`)

	wantContains(t, "text", onlyCheckRun(t, fake).Output.Text, "`E1`", "…", "and 1 more")
}
