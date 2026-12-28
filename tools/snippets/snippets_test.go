package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const taskfile = `version: '3'

tasks:
  # begin-snippet: docs
  docs:
    cmds:
      - echo hi
  # end-snippet
  other:
    cmds: [echo x]
`

// tree writes files, by slash path, under a new root, and returns it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()

	root := t.TempDir()

	for name, data := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func runIn(t *testing.T, root string, args ...string) (code int, stdout, stderr string) {
	t.Helper()

	var out, errOut bytes.Buffer

	code = run(append([]string{"-root", root}, args...), &out, &errOut)

	return code, out.String(), errOut.String()
}

func read(t *testing.T, root, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestFillsARegionDedentedWithoutItsMarkers(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]string{
		"docs/tools/go-task/code/Taskfile.yml": taskfile,
		"docs/tools/go-task.md":                "# go-task\n\n<!-- snippet: go-task/code/Taskfile.yml#docs -->\n<!-- endSnippet -->\n\nafter\n",
	})

	code, stdout, stderr := runIn(t, root, filepath.Join(root, "docs/tools/go-task.md"))
	if code != 0 {
		t.Fatalf("exit %d, stderr:\n%s", code, stderr)
	}

	want := "# go-task\n\n<!-- snippet: go-task/code/Taskfile.yml#docs -->\n```yaml\ndocs:\n  cmds:\n    - echo hi\n```\n<!-- endSnippet -->\n\nafter\n"
	if got := read(t, root, "docs/tools/go-task.md"); got != want {
		t.Errorf("page is\n%s\nwant\n%s", got, want)
	}

	wantOut := "docs/tools/go-task.md:3: go-task/code/Taskfile.yml#docs: updated\n" +
		"snippets: 1 in 1 pages: 0 ok, 1 updated, 0 pages with errors\n"
	if stdout != wantOut {
		t.Errorf("stdout is\n%s\nwant\n%s", stdout, wantOut)
	}

	code, stdout, _ = runIn(t, root, filepath.Join(root, "docs/tools/go-task.md"))

	wantOut = "docs/tools/go-task.md:3: go-task/code/Taskfile.yml#docs: ok\n" +
		"snippets: 1 in 1 pages: 1 ok, 0 updated, 0 pages with errors\n"
	if code != 0 || stdout != wantOut {
		t.Errorf("a second run gave exit %d and stdout\n%s\nwant 0 and\n%s", code, stdout, wantOut)
	}
}

func TestCheckReportsAStalePageAndWritesNothing(t *testing.T) {
	t.Parallel()

	page := "<!-- snippet: code/Taskfile.yml#docs -->\n```yaml\ndocs: old\n```\n<!-- endSnippet -->\n"
	root := tree(t, map[string]string{
		"docs/code/Taskfile.yml": taskfile,
		"docs/page.md":           page,
	})

	code, stdout, _ := runIn(t, root, "-check", filepath.Join(root, "docs/page.md"))
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}

	for _, want := range []string{
		"docs/page.md:1: code/Taskfile.yml#docs: stale, run task snippets:fix\n",
		"  - docs: old\n",
		"  + docs:\n",
		"snippets: 1 in 1 pages: 0 ok, 1 stale, 0 pages with errors\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout doesn't contain %q:\n%s", want, stdout)
		}
	}

	if got := read(t, root, "docs/page.md"); got != page {
		t.Errorf("-check changed the page to\n%s", got)
	}

	if code, _, _ := runIn(t, root, filepath.Join(root, "docs/page.md")); code != 0 {
		t.Fatalf("filling exited %d", code)
	}

	code, stdout, stderr := runIn(t, root, "-check", filepath.Join(root, "docs/page.md"))
	if code != 0 || !strings.Contains(stdout, "docs/page.md:1: code/Taskfile.yml#docs: ok\n") {
		t.Errorf("-check after filling exited %d, stdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}

func TestWholeFileJSONCAndFences(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]string{
		"code/package.jsonc": "{\n  // begin-snippet: lint\n  \"lint\": \"echo http://x\",\n  // end-snippet\n  // a note\n  \"b\": 1\n}\n",
		"code/checks.py":     "def f() -> str:\n    return \"```\"\n",
		"code/Makefile":      "lint:\n\techo hi\n",
		"code/checks.sh":     "set -Eeuo pipefail\n",
		"code/mise.toml":     "[tasks.a]\nrun = \"a\"\n",
		"page.md": strings.Join([]string{
			"<!-- snippet: code/package.jsonc -->", "<!-- endSnippet -->",
			"<!-- snippet: code/package.jsonc#lint -->", "<!-- endSnippet -->",
			"<!-- snippet: code/checks.py -->", "<!-- endSnippet -->",
			"<!-- snippet: code/Makefile -->", "<!-- endSnippet -->",
			"<!-- snippet: code/checks.sh -->", "<!-- endSnippet -->",
			"<!-- snippet: code/mise.toml -->", "<!-- endSnippet -->",
		}, "\n") + "\n",
	})

	if code, _, stderr := runIn(t, root, filepath.Join(root, "page.md")); code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}

	got := read(t, root, "page.md")

	for _, want := range []string{
		"<!-- snippet: code/package.jsonc -->\n```json\n{\n  \"lint\": \"echo http://x\",\n  \"b\": 1\n}\n```\n",
		"<!-- snippet: code/package.jsonc#lint -->\n```json\n\"lint\": \"echo http://x\",\n```\n",
		"<!-- snippet: code/checks.py -->\n````python\ndef f() -> str:\n    return \"```\"\n````\n",
		"<!-- snippet: code/Makefile -->\n```make\nlint:\n\techo hi\n```\n",
		"<!-- snippet: code/checks.sh -->\n```bash\n",
		"<!-- snippet: code/mise.toml -->\n```toml\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("page doesn't contain\n%s\nin\n%s", want, got)
		}
	}
}

func TestMarkersInAFencedBlockAreLeftAlone(t *testing.T) {
	t.Parallel()

	page := "````markdown\n<!-- snippet: missing.yml -->\n<!-- endSnippet -->\n````\n"
	root := tree(t, map[string]string{"page.md": page})

	if code, _, stderr := runIn(t, root, "-check", filepath.Join(root, "page.md")); code != 0 {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
}

func TestOnlyAClosingFenceLineEndsAFencedBlock(t *testing.T) {
	t.Parallel()

	for _, inside := range []string{"```python", "    ```", "~~~", "``"} {
		page := "```markdown\n" + inside + "\n<!-- snippet: missing.yml -->\n<!-- endSnippet -->\n```\n"
		root := tree(t, map[string]string{"page.md": page})

		if code, _, stderr := runIn(t, root, "-check", filepath.Join(root, "page.md")); code != 0 {
			t.Errorf("%q closed the block: exit %d:\n%s", inside, code, stderr)
		}
	}

	page := "````markdown\n``` \n````  \n<!-- snippet: missing.yml -->\n<!-- endSnippet -->\n"
	root := tree(t, map[string]string{"page.md": page})

	if code, _, _ := runIn(t, root, "-check", filepath.Join(root, "page.md")); code != 1 {
		t.Errorf("a longer closing fence with trailing spaces didn't close the block: exit %d", code)
	}
}

func TestInlineCodeStartingALineIsNotAFence(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]string{"page.md": "```code``` is shown\n<!-- snippet: missing.yml -->\n<!-- endSnippet -->\n"})

	if code, _, stderr := runIn(t, root, "-check", filepath.Join(root, "page.md")); code != 1 || !strings.Contains(stderr, "missing.yml") {
		t.Errorf("a line of inline code opened a fence: exit %d, stderr %q", code, stderr)
	}
}

func TestMarkersInAFilledBlockAreLeftAlone(t *testing.T) {
	t.Parallel()

	root := tree(t, map[string]string{
		"page.sh": "cat <<'EOF'\n<!-- endSnippet -->\n<!-- snippet: other.sh -->\nEOF\n",
		"page.md": "<!-- snippet: page.sh -->\n<!-- endSnippet -->\n\nafter\n",
	})

	if code, _, stderr := runIn(t, root, filepath.Join(root, "page.md")); code != 0 {
		t.Fatalf("filling exited %d:\n%s", code, stderr)
	}

	filled := read(t, root, "page.md")

	for _, args := range [][]string{{"-check"}, {}} {
		code, stdout, stderr := runIn(t, root, append(args, filepath.Join(root, "page.md"))...)
		if code != 0 || !strings.Contains(stdout, "page.md:1: page.sh: ok\n") {
			t.Errorf("args %v: exit %d, stdout:\n%s\nstderr:\n%s", args, code, stdout, stderr)
		}
	}

	if got := read(t, root, "page.md"); got != filled {
		t.Errorf("a second fill changed the page to\n%s\nfrom\n%s", got, filled)
	}
}

func TestPathsResolveFromThePageWhereverItRuns(t *testing.T) {
	root := tree(t, map[string]string{
		"docs/tools/bash/code/checks.sh": "# begin-snippet: tee\necho tee\n# end-snippet\n",
		"docs/integration.md":            "<!-- snippet: tools/bash/code/checks.sh#tee -->\n<!-- endSnippet -->\n",
	})

	t.Chdir(filepath.Join(root, "docs", "tools"))

	if code, _, stderr := runIn(t, "../..", "../integration.md"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}

	if got := read(t, root, "docs/integration.md"); !strings.Contains(got, "```bash\necho tee\n```") {
		t.Errorf("page is\n%s", got)
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		files map[string]string
		page  string
		want  string
	}{
		{"missing file", nil, "<!-- snippet: nope.sh -->\n<!-- endSnippet -->\n", "page.md:1: snippet file nope.sh:"},
		{"missing region", map[string]string{"a.sh": "echo\n"}, "<!-- snippet: a.sh#x -->\n<!-- endSnippet -->\n", `page.md:1: snippet file a.sh has no region "x"`},
		{"no endSnippet", map[string]string{"a.sh": "echo\n"}, "<!-- snippet: a.sh -->\n", "page.md:1: <!-- snippet: --> with no <!-- endSnippet -->"},
		{"malformed marker", map[string]string{"a.sh": "echo\n"}, "<!-- snippet: a.sh  -->\n<!-- endSnippet -->\n", "page.md:1: malformed snippet marker"},
		{"marker with CRLF", map[string]string{"a.sh": "echo\n"}, "<!-- snippet: a.sh -->\r\n<!-- endSnippet -->\r\n", "page.md:1: malformed snippet marker"},
		{"stray endSnippet", nil, "text\n<!-- endSnippet -->\n", "page.md:2: <!-- endSnippet --> with no <!-- snippet: --> before it"},
		{"unclosed region", map[string]string{"a.sh": "# begin-snippet: x\necho\n"}, "<!-- snippet: a.sh#x -->\n<!-- endSnippet -->\n", `a.sh:1: region "x" has no end-snippet`},
		{"nested regions", map[string]string{"a.sh": "# begin-snippet: x\n# begin-snippet: y\n# end-snippet\n# end-snippet\n"}, "<!-- snippet: a.sh -->\n<!-- endSnippet -->\n", `a.sh:2: begin-snippet inside region "x"`},
		{"duplicate regions", map[string]string{"a.sh": "# begin-snippet: x\n# end-snippet\n# begin-snippet: x\n# end-snippet\n"}, "<!-- snippet: a.sh -->\n<!-- endSnippet -->\n", `a.sh:3: region "x" is already defined`},
		{"end without begin", map[string]string{"a.sh": "# end-snippet\n"}, "<!-- snippet: a.sh -->\n<!-- endSnippet -->\n", "a.sh:1: end-snippet with no begin-snippet"},
		{"bad region name", map[string]string{"a.sh": "# begin-snippet: X\n# end-snippet\n"}, "<!-- snippet: a.sh -->\n<!-- endSnippet -->\n", `a.sh:1: region name "X"`},
		{"unknown language", map[string]string{"a.txt": "x\n"}, "<!-- snippet: a.txt -->\n<!-- endSnippet -->\n", "page.md:1: snippet file a.txt has no known language"},
		{"absolute path", nil, "<!-- snippet: /etc/hosts.sh -->\n<!-- endSnippet -->\n", "is absolute"},
		{"backslash", nil, "<!-- snippet: a\\b.sh -->\n<!-- endSnippet -->\n", `has a \`},
		{"climbs out", nil, "<!-- snippet: ../a.sh -->\n<!-- endSnippet -->\n", "is outside the root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			files := map[string]string{"page.md": tc.page}
			maps.Copy(files, tc.files)

			root := tree(t, files)

			for _, args := range [][]string{{"-check"}, {}} {
				code, stdout, stderr := runIn(t, root, append(args, filepath.Join(root, "page.md"))...)
				if code != 1 || !strings.Contains(stderr, tc.want) {
					t.Errorf("args %v: exit %d, stderr %q, want 1 and %q", args, code, stderr, tc.want)
				}

				if !strings.HasSuffix(stdout, ", 1 pages with errors\n") {
					t.Errorf("args %v: stdout %q doesn't count the page with errors", args, stdout)
				}
			}

			if got := read(t, root, "page.md"); got != tc.page {
				t.Errorf("the page changed to %q", got)
			}
		})
	}
}

func TestSymlinkOutOfTheRootIsRefused(t *testing.T) {
	t.Parallel()

	outside := tree(t, map[string]string{"secret.sh": "echo secret\n"})
	root := tree(t, map[string]string{"page.md": "<!-- snippet: link.sh -->\n<!-- endSnippet -->\n"})

	if err := os.Symlink(filepath.Join(outside, "secret.sh"), filepath.Join(root, "link.sh")); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runIn(t, root, filepath.Join(root, "page.md"))
	if code != 1 || !strings.Contains(stderr, "page.md:1: snippet file link.sh:") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestAPageOutsideTheRootIsRefused(t *testing.T) {
	t.Parallel()

	outside := tree(t, map[string]string{"page.md": "x\n"})
	root := tree(t, nil)

	code, _, stderr := runIn(t, root, filepath.Join(outside, "page.md"))
	if code != 1 || !strings.Contains(stderr, "outside the root") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()

	if code, _, stderr := runIn(t, t.TempDir()); code != 2 || !strings.Contains(stderr, "no Markdown files") {
		t.Errorf("no files: exit %d, stderr %q", code, stderr)
	}

	var out, errOut bytes.Buffer
	if code := run([]string{"-nope"}, &out, &errOut); code != 2 {
		t.Errorf("bad flag: exit %d", code)
	}

	if code, _, _ := runIn(t, filepath.Join(t.TempDir(), "missing"), "a.md"); code != 2 {
		t.Errorf("missing root: exit %d", code)
	}
}
