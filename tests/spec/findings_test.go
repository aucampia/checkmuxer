package spec_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

type sarifResult struct {
	rule, level, uri, message string
	startLine, endLine        int
}

// sarif is a SARIF document with one run of the tool "demo-lint".
func sarif(results ...sarifResult) string {
	rs := make([]map[string]any, 0, len(results))
	for _, r := range results {
		res := map[string]any{
			"ruleId":  r.rule,
			"message": map[string]any{"text": r.message},
			"locations": []any{map[string]any{"physicalLocation": map[string]any{
				"artifactLocation": map[string]any{"uri": r.uri},
				"region":           map[string]any{"startLine": r.startLine, "endLine": r.endLine},
			}}},
		}
		if r.level != "" {
			res["level"] = r.level
		}

		rs = append(rs, res)
	}

	doc, err := json.Marshal(map[string]any{
		"version": "2.1.0",
		"runs": []any{map[string]any{
			"tool":    map[string]any{"driver": map[string]any{"name": "demo-lint"}},
			"results": rs,
		}},
	})
	if err != nil {
		panic(err)
	}

	return string(doc)
}

// printing returns a command that prints the file holding content and exits
// with code.
func printing(t *testing.T, content string, code int) []string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return []string{"sh", "-c", fmt.Sprintf(`cat "$1"; echo "stderr from the tool" >&2; exit %d`, code), "sh", path}
}

func workspace(t *testing.T, env spec.Env) (spec.Env, string) {
	t.Helper()

	dir := t.TempDir()

	return env.With("GITHUB_WORKSPACE", dir), dir
}

func TestRunFormatSARIFAnnotatesEachFinding(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	doc := sarif(
		sarifResult{"E1", "error", "src/a.go", "broken", 3, 4},
		sarifResult{"W1", "warning", "src/b.go", "dubious", 7, 7},
		sarifResult{"N1", "note", "src/c.go", "a thought", 1, 1},
		sarifResult{"D1", "", "src/d.go", "no level", 2, 2},
	)

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, doc, 0)...)
	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1, since the command exited 0 with findings: %+v", res.ExitCode, res)
	}

	if strings.Contains(res.Stdout, "demo-lint") || !strings.Contains(res.Stderr, "stderr from the tool") {
		t.Errorf("stdout = %q, stderr = %q, want the SARIF kept out of the job log and stderr in it", res.Stdout, res.Stderr)
	}

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" {
		t.Errorf("conclusion = %q, want failure", run.Conclusion)
	}

	if !strings.Contains(run.Output.Summary, "4 findings") {
		t.Errorf("summary = %q, want it to count 4 findings", run.Output.Summary)
	}

	for _, want := range []string{"E1", "src/a.go:3", "broken", "stderr from the tool"} {
		if !strings.Contains(run.Output.Text, want) {
			t.Errorf("text = %q, want it to hold %q", run.Output.Text, want)
		}
	}

	want := map[string]githubfake.Annotation{
		"src/a.go": {Path: "src/a.go", StartLine: 3, EndLine: 4, AnnotationLevel: "failure", Message: "broken", Title: "E1"},
		"src/b.go": {Path: "src/b.go", StartLine: 7, EndLine: 7, AnnotationLevel: "warning", Message: "dubious", Title: "W1"},
		"src/c.go": {Path: "src/c.go", StartLine: 1, EndLine: 1, AnnotationLevel: "notice", Message: "a thought", Title: "N1"},
		"src/d.go": {Path: "src/d.go", StartLine: 2, EndLine: 2, AnnotationLevel: "warning", Message: "no level", Title: "D1"},
	}

	if len(run.Annotations) != len(want) {
		t.Fatalf("annotations = %+v, want %d", run.Annotations, len(want))
	}

	for _, a := range run.Annotations {
		w := want[a.Path]
		if a.Path != w.Path || a.StartLine != w.StartLine || a.EndLine != w.EndLine ||
			a.AnnotationLevel != w.AnnotationLevel || a.Message != w.Message || a.Title != w.Title {
			t.Errorf("annotation = %+v, want %+v", a, w)
		}
	}
}

func TestRunAnnotatesAFindingWithABlankMessage(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	doc := sarif(
		sarifResult{"E1", "error", "a.go", "", 1, 1},
		sarifResult{"E2", "error", "a.go", " \n\t", 2, 2},
		sarifResult{"E3", "error", "a.go", "broken", 3, 3},
	)

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, doc, 0)...)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...), 1)

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || len(run.Annotations) != 3 {
		t.Fatalf("got conclusion %q and annotations %+v, want failure and 3", run.Conclusion, run.Annotations)
	}

	for i, want := range []string{"The tool gave no message.", "The tool gave no message.", "broken"} {
		if got := run.Annotations[i].Message; got != want {
			t.Errorf("message %d = %q, want %q", i, got, want)
		}
	}
}

func TestRunCutsLongAnnotationsVisiblyToFitGitHub(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	fits := sarifResult{strings.Repeat("é", 255), "error", "a.go", strings.Repeat("x", 65_535), 1, 1}
	// The x puts the limit in the middle of a character.
	long := sarifResult{strings.Repeat("é", 256), "error", "a.go", "x" + strings.Repeat("é", 40_000), 2, 2}

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, sarif(fits, long), 0)...)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...), 1)

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || len(run.Annotations) != 2 {
		t.Fatalf("got conclusion %q and %d annotations, want failure and 2", run.Conclusion, len(run.Annotations))
	}

	if a := run.Annotations[0]; a.Title != fits.rule || a.Message != fits.message {
		t.Errorf("an annotation at the limits was changed: a title of %d bytes, a message of %d", len(a.Title), len(a.Message))
	}

	a := run.Annotations[1]
	if want := strings.Repeat("é", 254) + "…"; a.Title != want {
		t.Errorf("title = %q, want %q", a.Title, want)
	}

	if want := "x" + strings.Repeat("é", 32_765) + "…"; a.Message != want {
		t.Errorf("message is %d bytes ending in %q, want %d ending in …", len(a.Message), a.Message[max(0, len(a.Message)-8):], len(want))
	}
}

func TestRunFormatSARIFAnnotatesPast50InBatches(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	results := make([]sarifResult, 120)
	for i := range results {
		results[i] = sarifResult{"W", "warning", "src/many.go", fmt.Sprintf("finding %d", i), i + 1, i + 1}
	}

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, sarif(results...), 1)...)
	if res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...); res.ExitCode != 1 {
		t.Errorf("exit code = %d, want the command's 1: %+v", res.ExitCode, res)
	}

	if run := onlyCheckRun(t, fake); len(run.Annotations) != len(results) || run.Conclusion != "failure" {
		t.Errorf("got %d annotations and conclusion %q, want %d and failure", len(run.Annotations), run.Conclusion, len(results))
	}
}

func TestRunFormatSARIFWithNoFindingsSucceeds(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, sarif(), 0)...)
	if res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...); res.ExitCode != 0 {
		t.Errorf("exit code = %d, want 0: %+v", res.ExitCode, res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" || len(run.Annotations) != 0 {
		t.Errorf("check run = %+v, want success with no annotations", run)
	}
}

func TestRunFormatSARIFAnnotatesPathsRelativeToTheWorkspace(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, ws := workspace(t, spec.ActionsEnv(t, fake))

	sub := filepath.Join(ws, "infra", "tf")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}

	doc := sarif(
		sarifResult{"R", "error", "main.tf", "relative to where the tool ran", 1, 1},
		sarifResult{"A", "error", "file://" + filepath.Join(ws, "src", "abs.go"), "absolute", 2, 2},
		sarifResult{"O", "error", "file:///elsewhere/outside.go", "outside the workspace", 3, 3},
	)

	args := append([]string{"run", "--findings-format", "sarif", "--name", "lint", "--"}, printing(t, doc, 1)...)
	spec.Checkmuxer(t, spec.Options{Env: env, Dir: sub}, args...)

	run := onlyCheckRun(t, fake)

	paths := map[string]bool{}
	for _, a := range run.Annotations {
		paths[a.Path] = true
	}

	if !paths["infra/tf/main.tf"] || !paths["src/abs.go"] || len(paths) != 2 {
		t.Errorf("annotation paths = %v, want infra/tf/main.tf and src/abs.go only", paths)
	}

	if !strings.Contains(run.Output.Text, "outside the workspace") {
		t.Errorf("text = %q, want the finding outside the workspace listed", run.Output.Text)
	}
}

func TestRunFormatSARIFFailsOnOutputThatIsntSARIF(t *testing.T) {
	t.Parallel()

	for name, output := range map[string]string{"not JSON": "all good, no SARIF here\n", "empty": "", "JSON but not SARIF": `{"results": []}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env, dir := workspace(t, spec.ActionsEnv(t, fake))

			args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "lint", "--"}, printing(t, output, 0)...)
			if res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...); res.ExitCode != 1 {
				t.Errorf("exit code = %d, want 1: %+v", res.ExitCode, res)
			}

			run := onlyCheckRun(t, fake)
			if run.Conclusion != "failure" || !strings.Contains(run.Output.Text, strings.TrimSpace(output)) {
				t.Errorf("check run = %+v, want failure with the raw output", run)
			}

			if n := len(fake.SARIFUploads()); n != 0 {
				t.Errorf("%d SARIF uploads, want none", n)
			}
		})
	}
}

func TestRunFormatGitLabAnnotatesCodeQualityFindings(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	doc := `[
	  {"description": "blocks", "check_name": "B", "fingerprint": "1", "severity": "blocker", "location": {"path": "a.py", "lines": {"begin": 2, "end": 3}}},
	  {"description": "minor", "check_name": "M", "fingerprint": "2", "severity": "minor", "location": {"path": "b.py", "positions": {"begin": {"line": 5, "column": 1}, "end": {"line": 5, "column": 9}}}},
	  {"description": "info", "check_name": "I", "fingerprint": "3", "severity": "info", "location": {"path": "c.py", "lines": {"begin": 1}}}
	]`

	args := append([]string{"run", "--findings-format", "gitlab", "--name", "typecheck", "--"}, printing(t, doc, 0)...)
	if res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...); res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1: %+v", res.ExitCode, res)
	}

	want := map[string]string{"a.py:2-3": "failure", "b.py:5-5": "warning", "c.py:1-1": "notice"}
	got := map[string]string{}

	for _, a := range onlyCheckRun(t, fake).Annotations {
		got[fmt.Sprintf("%s:%d-%d", a.Path, a.StartLine, a.EndLine)] = a.AnnotationLevel
	}

	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("annotations = %v, want %v", got, want)
	}
}

func TestRunCodeScanningUploadsTheSARIF(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "zizmor", "--"},
		printing(t, sarif(sarifResult{"Z", "error", "a.yml", "injection", 1, 1}), 0)...)
	spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

	ups := fake.SARIFUploads()
	if len(ups) != 1 {
		t.Fatalf("SARIF uploads = %+v, want one", ups)
	}

	up := ups[0]
	if up.CommitSHA != spec.HeadSHA || up.Ref != "refs/pull/7/head" || up.CheckoutURI != "file://"+dir {
		t.Errorf("upload = commit %s, ref %s, checkout_uri %s; want the head sha, refs/pull/7/head and file://%s",
			up.CommitSHA, up.Ref, up.CheckoutURI, dir)
	}

	var doc struct {
		Runs []struct {
			AutomationDetails struct {
				ID string `json:"id"`
			} `json:"automationDetails"`
		} `json:"runs"`
	}

	if err := json.Unmarshal(up.SARIF, &doc); err != nil || len(doc.Runs) != 1 || doc.Runs[0].AutomationDetails.ID != "zizmor/" {
		t.Errorf("uploaded SARIF = %s (%v), want its run's automationDetails.id to be zizmor/", up.SARIF, err)
	}

	if run := onlyCheckRun(t, fake); len(run.Annotations) != 1 {
		t.Errorf("annotations = %+v, want one, as without code scanning", run.Annotations)
	}
}

func TestRunCodeScanningRefusedChangesNothingElse(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/octo/repo/code-scanning/", Times: 100, Status: http.StatusForbidden})

	args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "zizmor", "--"}, printing(t, sarif(), 0)...)
	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "::warning::") {
		t.Errorf("result = %+v, want exit code 0 and a warning", res)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" {
		t.Errorf("conclusion = %q, want success", run.Conclusion)
	}
}

func TestRunFormatOutsideActionsPrintsTheFindings(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t)
	doc := sarif(sarifResult{"E1", "error", "src/a.go", "broken", 3, 3})

	args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "lint", "--"}, printing(t, doc, 0)...)
	res := spec.Checkmuxer(t, spec.Options{Env: env}, args...)

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1: %+v", res.ExitCode, res)
	}

	if strings.Contains(res.Stdout, "demo-lint") || !strings.Contains(res.Stderr, "src/a.go:3") || !strings.Contains(res.Stderr, "broken") {
		t.Errorf("stdout = %q, stderr = %q, want the findings on stderr and no SARIF", res.Stdout, res.Stderr)
	}
}

func TestRunCodeScanningNeedsFormatSARIF(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--code-scanning"}, {"--findings-format", "gitlab", "--code-scanning"}} {
		res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, append(append([]string{"run"}, args...), "--", "true")...)
		if res.ExitCode != 2 || !strings.Contains(res.Stderr, "--findings-format sarif") {
			t.Errorf("run %v = %+v, want a usage error naming --findings-format sarif", args, res)
		}
	}
}

func TestRunCodeScanningCategoriesAreTheNamespaces(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake).With("CHECKMUXER_NAMESPACE", "linux"))
	doc := `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"a"}},"results":[]},` +
		`{"tool":{"driver":{"name":"b"}},"automationDetails":{"id":"TOOLID"},"results":[]}]}`

	args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "lint", "--"}, printing(t, doc, 0)...)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...), 0)
	wantCategories(t, fake, "linux/lint/", "linux/TOOLID")
}

func TestRunCodeScanningPutsASlashAfterTheNamespaceInAToolsOwnID(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake).With("CHECKMUXER_NAMESPACE", "linux", "CHECKMUXER_NAMESPACE_SEPARATOR", ":"))
	doc := `{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"a"}},"automationDetails":{"id":"TOOLID"},"results":[]}]}`

	args := append([]string{"run", "--findings-format", "sarif", "--code-scanning", "--name", "lint", "--"}, printing(t, doc, 0)...)
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...), 0)
	wantCategories(t, fake, "linux/TOOLID")
}

func wantCategories(t *testing.T, fake *githubfake.Server, want ...string) {
	t.Helper()

	ups := fake.SARIFUploads()
	if len(ups) != 1 {
		t.Fatalf("SARIF uploads = %+v, want one", ups)
	}

	var doc struct {
		Runs []struct {
			AutomationDetails struct {
				ID string `json:"id"`
			} `json:"automationDetails"`
		} `json:"runs"`
	}

	if err := json.Unmarshal(ups[0].SARIF, &doc); err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, run := range doc.Runs {
		got = append(got, run.AutomationDetails.ID)
	}

	if !slices.Equal(got, want) {
		t.Errorf("categories = %q, want %q", got, want)
	}
}
