package spec_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// linesInOrder says each line of block, blank lines and "..." aside,
// appears in file, in the same order.
func linesInOrder(block, file string) (missing string, ok bool) {
	fileLines := strings.Split(file, "\n")
	at := 0

	for line := range strings.SplitSeq(block, "\n") {
		if strings.TrimSpace(line) == "" || strings.TrimSpace(line) == "..." {
			continue
		}

		found := false

		for ; at < len(fileLines); at++ {
			if fileLines[at] == line {
				found = true
				at++

				break
			}
		}

		if !found {
			return line, false
		}
	}

	return "", true
}

func TestDocBlocksMatchTheExamples(t *testing.T) {
	t.Parallel()

	blocks, comments := spec.DocBlocks(t)
	if len(blocks) < 15 {
		t.Fatalf("found %d named blocks in docs/, want the examples' blocks", len(blocks))
	}

	if comments != len(blocks) {
		t.Errorf("found %d example comments in docs/ but %d named blocks: a comment isn't followed by a code block", comments, len(blocks))
	}

	for _, b := range blocks {
		if !strings.HasPrefix(b.Name, "examples/") {
			continue
		}

		if missing, ok := linesInOrder(b.Text, spec.RepoFile(t, b.Name)); !ok {
			t.Errorf("%s's block for %s has a line that isn't in it, in order: %q", b.Doc, b.Name, missing)
		}
	}
}

func TestDocsShowWhatBeginFIFOEvalPrints(t *testing.T) {
	t.Parallel()

	var want, doc string

	blocks, _ := spec.DocBlocks(t)
	for _, b := range blocks {
		if b.Name == "begin-fifo-eval-output" {
			want, doc = b.Text, b.Doc
		}
	}

	if want == "" {
		t.Fatal("no doc under docs/ shows begin-fifo-eval-output")
	}

	fake := spec.Fake(t)
	res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "begin", "--fifo", "--eval", "docs-eval")

	got := regexp.MustCompile(`'/[^']*/(stdout|stderr)'`).ReplaceAllString(res.Stdout, "'/path/to/$1'")
	if got != want {
		t.Errorf("begin --fifo --eval printed\n%s\nwhere %s shows\n%s", got, doc, want)
	}

	spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "end", "docs-eval", "0")
}
