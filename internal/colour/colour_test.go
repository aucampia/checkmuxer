package colour_test

import (
	"bytes"
	"testing"

	"github.com/aucampia/checkmuxer/internal/colour"
)

func TestEnabledIsOffForAWriterThatIsNoFile(t *testing.T) {
	t.Parallel()

	unset := func(string) (string, bool) { return "", false }
	if colour.Enabled(colour.Auto, &bytes.Buffer{}, unset) {
		t.Error("Enabled = true")
	}
}

func TestConclusionAndStatusColours(t *testing.T) {
	t.Parallel()

	p := colour.New(true)

	for conclusion, want := range map[string]string{
		"success": p.Success("x"), "failure": p.Error("x"), "timed_out": p.Error("x"),
		"action_required": p.Error("x"), "": p.Pending("x"), "queued": p.Pending("x"),
		"in_progress": p.Pending("x"), "cancelled": p.Dim("x"),
	} {
		if got := p.Conclusion(conclusion, "x"); got != want {
			t.Errorf("Conclusion(%q) = %q, want %q", conclusion, got, want)
		}
	}

	for status, want := range map[int]string{
		101: "x", 200: p.Success("x"), 302: "x", 404: p.Warning("x"), 502: p.Error("x"),
	} {
		if got := p.Status(status, "x"); got != want {
			t.Errorf("Status(%d) = %q, want %q", status, got, want)
		}
	}

	if got := p.Error(""); got != "" {
		t.Errorf("Error of nothing = %q", got)
	}
}
