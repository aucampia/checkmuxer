package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

func TestReportShowsEveryKindOfResult(t *testing.T) {
	t.Parallel()

	run := func(name, status, conclusion string) githubfake.CheckRun {
		return githubfake.CheckRun{Name: name, Status: status, Conclusion: conclusion, StartedAt: "0"}
	}
	located := run("located", "completed", "neutral")
	located.Annotations = []githubfake.Annotation{
		{AnnotationLevel: "notice", Message: "nowhere"},
		{AnnotationLevel: "notice", Path: "a.go", Message: "somewhere"},
		{AnnotationLevel: "notice", StartLine: 5, Message: "some line"},
	}

	got, err := renderReport(formatMarkdown, nil, []githubfake.CheckRun{
		located,
		run("slow", "completed", "timed_out"),
		run("skipped", "completed", "neutral"),
		run("running", "in_progress", ""),
	}, []githubfake.SARIFUpload{
		{SARIF: []byte("not JSON")},
		{ToolName: "lint", SARIF: []byte(`{"runs":[{"results":[
			{"ruleId":"r","message":{"text":"m"}},
			{"ruleId":"r","message":{"text":"m"},"locations":[{"physicalLocation":{"artifactLocation":{"uri":"a.go"}}}]}
		]}]}`)},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"It took 4 check runs: ⏳ 1 in_progress, ❌ 1 timed_out, ➖ 2 neutral.",
		"## ❌ slow", "## ➖ skipped", "## ⏳ running",
		"- `started_at`: *not set*",
		"upload from an unnamed tool", "- `results`: *not set*",
		// Findings lacking a level, a location, a line or a path.
		"- `results[]`: warning `r`: m\n",
		"- `results[]`: warning `r` at `a.go`: m\n",
		"- `output.annotations[]`: notice: nowhere\n",
		"- `output.annotations[]`: notice at `a.go`: somewhere\n",
		"- `output.annotations[]`: notice at line 5: some line\n",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}

func TestReportHidesBothPathsOfASymlinkedDirectory(t *testing.T) {
	t.Parallel()

	physical, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// The second link's path holds the physical one, and the first's doesn't.
	base := t.TempDir()
	for _, link := range []string{filepath.Join(base, "link"), filepath.Join(base, physical)} {
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(physical, link); err != nil {
			t.Fatal(err)
		}

		report, err := buildReport(&ranCommand{dir: link}, []githubfake.CheckRun{
			{Name: "lint", Output: githubfake.Output{Text: physical + "/a " + link + "/b"}},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}

		if got := report.CheckRuns[0].Output.Text; got != "./a ./b" {
			t.Errorf("ran in %s: output.text = %q, want both paths named .", link, got)
		}
	}
}
