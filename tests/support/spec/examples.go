package spec

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// DocBlock is a code block in a doc under docs/ that a comment names as the
// output it shows, as `<!-- output: NAME -->`.
type DocBlock struct {
	Doc  string
	Name string
	Text string
}

var (
	docBlock   = regexp.MustCompile("(?ms)^<!-- output: ([^ ]+) -->\\n+```[a-z]*\\n(.*?)^```")
	docComment = regexp.MustCompile("(?m)^<!-- output: ")
)

// DocBlocks returns the named code blocks in the Markdown files under docs/,
// with each file's in order, and how many `<!-- output: -->` comments there
// are in all, which is more than the blocks when one names no code block.
func DocBlocks(t *testing.T) (blocks []DocBlock, comments int) {
	t.Helper()

	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		t.Fatal(err)
	}

	defer root.Close()

	repo := root.FS()

	err = fs.WalkDir(repo, "docs", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}

		data, err := fs.ReadFile(repo, path)
		if err != nil {
			return err
		}

		comments += len(docComment.FindAllIndex(data, -1))

		for _, m := range docBlock.FindAllStringSubmatch(string(data), -1) {
			blocks = append(blocks, DocBlock{Doc: path, Name: m[1], Text: m[2]})
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return blocks, comments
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
