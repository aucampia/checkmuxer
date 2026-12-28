package cli

import (
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

func TestReportShowsEveryKindOfResult(t *testing.T) {
	t.Parallel()

	run := func(name, status, conclusion string) githubfake.CheckRun {
		return githubfake.CheckRun{Name: name, Status: status, Conclusion: conclusion, StartedAt: "0"}
	}
	got, err := renderReport(formatMarkdown, nil, []githubfake.CheckRun{
		run("slow", "completed", "timed_out"),
		run("skipped", "completed", "neutral"),
		run("running", "in_progress", ""),
	}, []githubfake.SARIFUpload{
		{SARIF: []byte("not JSON")},
		{ToolName: "lint", SARIF: []byte(`{"runs":[{"results":[{"ruleId":"r","message":{"text":"m"}}]}]}`)},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"It took 3 check runs: ⏳ 1 in_progress, ❌ 1 timed_out, ➖ 1 neutral.",
		"## ❌ slow", "## ➖ skipped", "## ⏳ running",
		"- `started_at`: *not set*",
		"upload from an unnamed tool", "- `results`: *not set*",
		// A result without a level or a location.
		"- `results[]`: warning `r` at `` line 0: m",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("report lacks %q:\n%s", want, got)
		}
	}
}
