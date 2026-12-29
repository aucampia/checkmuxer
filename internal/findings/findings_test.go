package findings_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/findings"
)

func TestParseRefusesWhatIsntTheFormat(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ format, data string }{
		{findings.SARIF, `{`},
		{findings.SARIF, `{"runs":[]}`},
		{findings.SARIF, `{"version":"2.1.0"}`},
		{findings.GitLab, `{}`},
		{findings.GitLab, `[1]`},
	} {
		if _, err := findings.Parse(tt.format, []byte(tt.data)); !errors.Is(err, findings.ErrNotFormat) {
			t.Errorf("Parse(%s, %s) = %v", tt.format, tt.data, err)
		}
	}

	if _, err := findings.Parse("junit", nil); err == nil || !strings.Contains(err.Error(), `unknown format "junit"`) {
		t.Errorf("Parse of an unknown format = %v", err)
	}
}

func TestParseSARIF(t *testing.T) {
	t.Parallel()

	got, err := findings.Parse(findings.SARIF, []byte(`{"version":"2.1.0","runs":[
		{"results":[]},
		{"results":[{"level":"none","message":{"text":"m"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}

	if want := []findings.Finding{{Level: findings.Notice, Message: "m"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, want %+v", got, want)
	}

	if got, err := findings.Parse(findings.SARIF, []byte(`{"version":"2.1.0","runs":[]}`)); err != nil || len(got) != 0 {
		t.Errorf("Parse of no runs = %+v, %v", got, err)
	}

	if got, err := findings.Parse(findings.GitLab, []byte(" [] ")); err != nil || len(got) != 0 {
		t.Errorf("Parse of an empty GitLab report = %+v, %v", got, err)
	}
}

func TestPath(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		location, workspace, want string
		ok                        bool
	}{
		{"", "/w", "", false},
		{"a.go", "/w", "sub/a.go", true},
		{"file:///w/a.go", "/w", "a.go", true},
		{"https://example.com/a.go", "/w", "", false},
		// Not a URI, so taken as a path.
		{"/w/100%.go", "/w", "100%.go", true},
		{"/w/a.go", "relative", "", false},
		{"/", "/w", "", false},
		{"/elsewhere/a.go", "/w", "", false},
	} {
		got, ok := findings.Finding{Location: tt.location}.Path("/w/sub", tt.workspace)
		if got != tt.want || ok != tt.ok {
			t.Errorf("Path of %q in %q = %q, %v, want %q, %v", tt.location, tt.workspace, got, ok, tt.want, tt.ok)
		}
	}
}

func TestList(t *testing.T) {
	t.Parallel()

	if got := findings.List(nil, 5, 100); got != "" {
		t.Errorf("List of nothing = %q", got)
	}

	fs := []findings.Finding{
		{Level: findings.Warning, Message: "no rule,\n no place"},
		{Level: findings.Failure, Rule: "R1", Location: "a.go", Message: "no line"},
		{Level: findings.Notice, Location: "b.go", StartLine: 3, Message: "left out"},
	}

	want := "- **warning**: no rule, no place\n- **failure** `R1` a.go: no line\n- and 1 more\n"
	if got := findings.List(fs, 2, 1000); got != want {
		t.Errorf("List = %q, want %q", got, want)
	}
}

func TestWithCategory(t *testing.T) {
	t.Parallel()

	got, err := findings.WithCategory([]byte(
		`{"runs":[{},{"automationDetails":{"guid":"g"}},{"automationDetails":{"id":"own"}},"not a run"]}`), "lint", "")
	if err != nil {
		t.Fatal(err)
	}

	var doc, want any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}

	if err := json.Unmarshal([]byte(`{"runs":[{"automationDetails":{"id":"lint"}},
		{"automationDetails":{"guid":"g","id":"lint"}},{"automationDetails":{"id":"own"}},"not a run"]}`), &want); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(doc, want) {
		t.Errorf("WithCategory = %s", got)
	}

	if got, err := findings.WithCategory([]byte(`{"version":"2.1.0"}`), "lint", ""); err != nil || string(got) != `{"version":"2.1.0"}` {
		t.Errorf("WithCategory without runs = %s, %v", got, err)
	}

	if _, err := findings.WithCategory([]byte("{"), "lint", ""); err == nil {
		t.Error("took a broken document")
	}
}

func TestListKeepsEachFindingOnOneLine(t *testing.T) {
	t.Parallel()

	got := findings.List([]findings.Finding{{Level: "failure", Rule: "a\n::error::b", Location: "c\n::error::d", StartLine: 1, Message: "e"}}, 1, 1000)
	if strings.Count(got, "\n") != 1 {
		t.Errorf("list = %q", got)
	}
}

func TestWithCategoryPrefixesTheToolsOwn(t *testing.T) {
	t.Parallel()

	got, err := findings.WithCategory([]byte(`{"runs":[{},{"automationDetails":{"id":"own"}},{"automationDetails":{"id":"/language:go/"}}]}`), "linux/lint/", "linux/")
	if err != nil {
		t.Fatal(err)
	}

	want := `{"runs":[{"automationDetails":{"id":"linux/lint/"}},{"automationDetails":{"id":"linux/own"}},{"automationDetails":{"id":"linux/language:go/"}}]}`
	if string(got) != want {
		t.Errorf("WithCategory = %s, want %s", got, want)
	}
}
