package spec

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// DocBlock is a code block in docs/usage.md that a comment names, as
// `<!-- example: NAME -->`.
type DocBlock struct {
	Name string
	Text string
}

var docBlock = regexp.MustCompile("(?ms)^<!-- example: ([^ ]+) -->\\n+```[a-z]*\\n(.*?)^```")

// DocBlocks returns the named code blocks in docs/usage.md, in order.
func DocBlocks(t *testing.T) []DocBlock {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(repoRoot, "docs", "usage.md"))
	if err != nil {
		t.Fatal(err)
	}

	matches := docBlock.FindAllStringSubmatch(string(data), -1)
	out := make([]DocBlock, 0, len(matches))

	for _, m := range matches {
		out = append(out, DocBlock{Name: m[1], Text: m[2]})
	}

	return out
}

// RepoFile reads a file by its path in the repository.
func RepoFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(repoRoot, path))
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}
