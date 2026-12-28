package checks_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aucampia/checkmuxer/internal/checks"
	"github.com/aucampia/checkmuxer/internal/github"
)

// reporter reports to a server that answers every call with status, and
// keeps each request's body.
func reporter(t *testing.T, status int, bodies *[]map[string]any) checks.GitHub {
	t.Helper()

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}

		*bodies = append(*bodies, body)

		w.WriteHeader(status)
		if _, err := io.WriteString(w, `{}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(s.Close)

	client, err := github.NewClient(github.Options{APIURL: s.URL})
	if err != nil {
		t.Fatal(err)
	}

	return checks.GitHub{Client: client, Owner: "o", Repo: "r", HeadSHA: "abc"}
}

func TestCompleteSendsOnlyTheAnnotationFieldsItHas(t *testing.T) {
	t.Parallel()

	var bodies []map[string]any

	err := reporter(t, http.StatusOK, &bodies).Complete(t.Context(), 1, checks.Completion{
		Annotations: []checks.Annotation{
			{Path: "a", StartLine: 3, StartColumn: 1, EndColumn: 2, Title: "t"},
			{Path: "a", StartLine: 3, EndLine: 5, StartColumn: 1, EndColumn: 2},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	output, _ := bodies[0]["output"].(map[string]any)
	got, err := json.Marshal(output["annotations"])
	if err != nil {
		t.Fatal(err)
	}

	want := `[{"annotation_level":"","end_column":2,"end_line":3,"message":"","path":"a","start_column":1,"start_line":3,"title":"t"},` +
		`{"annotation_level":"","end_line":5,"message":"","path":"a","start_line":3}]`

	if string(got) != want {
		t.Errorf("annotations = %s, want %s", got, want)
	}
}

func TestUploadSARIFLeavesOutWhatIsEmpty(t *testing.T) {
	t.Parallel()

	var bodies []map[string]any

	if _, err := reporter(t, http.StatusAccepted, &bodies).UploadSARIF(t.Context(), checks.Upload{Ref: "refs/heads/main"}); err != nil {
		t.Fatal(err)
	}

	for _, field := range []string{"checkout_uri", "tool_name"} {
		if v, ok := bodies[0][field]; ok {
			t.Errorf("%s = %v, want it left out", field, v)
		}
	}
}

func TestReportingFails(t *testing.T) {
	t.Parallel()

	var bodies []map[string]any

	g := reporter(t, http.StatusUnprocessableEntity, &bodies)

	if id, err := g.Create(t.Context(), checks.Start{}); err == nil || id != 0 {
		t.Errorf("Create = %d, %v", id, err)
	}

	if err := g.Complete(t.Context(), 1, checks.Completion{}); err == nil {
		t.Error("Complete succeeded")
	}

	if id, err := g.UploadSARIF(t.Context(), checks.Upload{}); err == nil || id != "" {
		t.Errorf("UploadSARIF = %q, %v", id, err)
	}
}

func TestConclusionOfNoPartsAndOfAHangup(t *testing.T) {
	t.Parallel()

	hangup := 129

	if got := checks.ConclusionOfParts(nil); got != checks.Success {
		t.Errorf("of no parts = %s", got)
	}

	if got := checks.ConclusionOfParts([]*int{&hangup}); got != checks.Cancelled {
		t.Errorf("of SIGHUP = %s", got)
	}
}
