package spec

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

// Example copies examples/NAME to a directory of the test's own, so runs
// in parallel don't share files, and returns it.
func Example(t *testing.T, name string) string {
	t.Helper()

	dst := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dst, exampleFiles{os.DirFS(filepath.Join(repoRoot, "examples", name))}); err != nil {
		t.Fatal(err)
	}

	return dst
}

// exampleFiles leaves out what running an example in place leaves behind,
// such as checkmuxer's state, whose FIFOs os.CopyFS can't copy, the
// Maven and Gradle examples' build output and the npm example's
// node_modules, which each copy installs for itself.
type exampleFiles struct{ fs.FS }

func (f exampleFiles) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.FS, name)

	return slices.DeleteFunc(entries, func(e fs.DirEntry) bool {
		return slices.Contains([]string{".cache", ".task", ".tmp", ".gradle", "build", "target", "node_modules"}, e.Name()) || (!e.Type().IsRegular() && !e.IsDir() && e.Type()&fs.ModeSymlink == 0)
	}), err
}

// ExampleTools is the PATH entry for the examples' fake tools.
func ExampleTools() string {
	return filepath.Join(repoRoot, "examples", "bin")
}

// Fail is the environment that makes the named fake tools fail.
func Fail(tools ...string) []string {
	return []string{"CHECKMUXER_EXAMPLE_FAIL", strings.Join(tools, ",")}
}

// JVMCaches points Maven and Gradle at the user's own caches, which a test's
// HOME of its own would hide, so the Maven and Gradle examples download their
// plugins and dependencies once rather than in every test. Gradle's daemon
// stops 10 seconds after its last build, so none outlives the tests for
// long.
func JVMCaches(t *testing.T) Env {
	t.Helper()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("finding HOME: %v", err)
	}

	return Env{
		"MAVEN_ARGS":       "-Dmaven.repo.local=" + filepath.Join(home, ".m2", "repository"),
		"GRADLE_USER_HOME": filepath.Join(home, ".gradle"),
		"GRADLE_OPTS":      "-Dorg.gradle.daemon.idletimeout=10000",
	}
}

// NpmCache points npm at the user's own cache, which a test's HOME of its
// own would hide, so the npm example's npm ci downloads its packages once
// rather than in every test.
func NpmCache(t *testing.T) []string {
	t.Helper()

	cache := os.Getenv("npm_config_cache")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatalf("finding HOME: %v", err)
		}

		cache = filepath.Join(home, ".npm")
	}

	return []string{"npm_config_cache", cache}
}
