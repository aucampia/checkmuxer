package spec_test

import (
	"regexp"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestDocOutputCommentsNameABlock(t *testing.T) {
	t.Parallel()

	blocks, comments := spec.DocBlocks(t)
	if comments != len(blocks) {
		t.Errorf("found %d output comments in docs/ but %d named blocks: a comment isn't followed by a code block", comments, len(blocks))
	}
}

func TestDocsShowWhatBeginFIFOEvalPrints(t *testing.T) {
	t.Parallel()

	var want, doc string

	blocks, _ := spec.DocBlocks(t)
	for _, b := range blocks {
		if b.Name == "begin-fifo-eval" {
			want, doc = b.Text, b.Doc
		}
	}

	if want == "" {
		t.Fatal("no doc under docs/ shows begin-fifo-eval")
	}

	fake := spec.Fake(t)
	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "begin", "--fifo", "--eval", "docs-eval")

	got := regexp.MustCompile(`'/[^']*/(stdout|stderr)'`).ReplaceAllString(res.Stdout, "'/path/to/$1'")
	got = regexp.MustCompile(`'/[^']*/traps-\d+'`).ReplaceAllString(got, "'/path/to/traps'")
	if got != want {
		t.Errorf("begin --fifo --eval printed\n%s\nwhere %s shows\n%s", got, doc, want)
	}

	spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "end", "docs-eval", "0")
}
