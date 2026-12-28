package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	pageBegin  = regexp.MustCompile(`^<!-- snippet: (\S+) -->$`)
	pageEnd    = regexp.MustCompile(`^<!-- endSnippet -->$`)
	pageLoose  = regexp.MustCompile(`^\s*<!--\s*(?:snippet|endSnippet)\b`)
	fenceOpen  = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	fenceClose = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})[ \t]*$")

	sourceBegin = regexp.MustCompile(`^\s*(?:#|//)\s*begin-snippet:\s*(\S*)\s*$`)
	sourceEnd   = regexp.MustCompile(`^\s*(?:#|//)\s*end-snippet\s*$`)
	regionName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	jsonComment = regexp.MustCompile(`^\s*//`)
	backticks   = regexp.MustCompile("`+")
)

// languages names the fence language of a snippet file by its base name,
// then by its extension.
var languages = map[string]string{
	"Makefile": "make",
	".yml":     "yaml",
	".yaml":    "yaml",
	".toml":    "toml",
	".json":    "json",
	".jsonc":   "json",
	".sh":      "bash",
	".py":      "python",
}

type embedder struct {
	root    *os.Root
	rootAbs string
}

type pageResult struct {
	// page is the page's path inside the root.
	page     string
	snippets []snippet
}

// snippet is one pair of page markers: the block between them and the block
// its region gives.
type snippet struct {
	line    int
	ref     string
	current []string
	want    []string
}

func (s snippet) fresh() bool {
	return slices.Equal(s.current, s.want)
}

// locError is an error at a line of a file, which prints as file:line.
type locError struct {
	file string
	line int
	msg  string
}

func (e *locError) Error() string {
	return fmt.Sprintf("%s:%d: %s", e.file, e.line, e.msg)
}

func newEmbedder(root string) (*embedder, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	r, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}

	return &embedder{root: r, rootAbs: abs}, nil
}

// rel gives a path on the command line as a slash path inside the root.
func (e *embedder) rel(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}

	rel, err := filepath.Rel(e.rootAbs, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: outside the root %s", name, e.rootAbs)
	}

	return filepath.ToSlash(rel), nil
}

// page fills or checks the snippets in one Markdown file.
func (e *embedder) page(name string, check bool) (pageResult, error) {
	var result pageResult

	rel, err := e.rel(name)
	if err != nil {
		return result, err
	}

	result.page = rel

	data, err := e.root.ReadFile(filepath.FromSlash(rel))
	if err != nil {
		return result, err
	}

	lines := strings.Split(string(data), "\n")

	var (
		out    []string
		fenced fence
	)

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)

		if fenced.step(line) {
			continue
		}

		m := pageBegin.FindStringSubmatch(line)
		if m == nil {
			if pageEnd.MatchString(line) {
				return result, &locError{rel, i + 1, "<!-- endSnippet --> with no <!-- snippet: --> before it"}
			}

			if pageLoose.MatchString(line) {
				return result, &locError{rel, i + 1, "malformed snippet marker, which has to be exactly <!-- snippet: PATH[#NAME] -->"}
			}

			continue
		}

		end := -1

		var inner fence

		for j := i + 1; j < len(lines); j++ {
			if inner.step(lines[j]) {
				continue
			}

			if pageBegin.MatchString(lines[j]) {
				break
			}

			if pageEnd.MatchString(lines[j]) {
				end = j

				break
			}
		}

		if end < 0 {
			return result, &locError{rel, i + 1, "<!-- snippet: --> with no <!-- endSnippet --> after it"}
		}

		block, err := e.block(rel, i+1, m[1])
		if err != nil {
			return result, err
		}

		result.snippets = append(result.snippets, snippet{line: i + 1, ref: m[1], current: lines[i+1 : end], want: block})

		out = append(out, block...)
		out = append(out, lines[end])
		i = end
	}

	if check {
		return result, nil
	}

	updated := strings.Join(out, "\n")
	if updated == string(data) {
		return result, nil
	}

	info, err := e.root.Stat(filepath.FromSlash(rel))
	if err != nil {
		return result, err
	}

	if err := e.root.WriteFile(filepath.FromSlash(rel), []byte(updated), info.Mode().Perm()); err != nil {
		return result, err
	}

	return result, nil
}

// fence follows the fenced code blocks of Markdown, line by line, as
// CommonMark has them.
type fence struct {
	// open is the opening fence of the block the last line was in, or "".
	open string
}

// opensFence says whether a fence of backticks or tildes, followed by info,
// opens a block: in CommonMark the info string of a backtick fence can't hold
// a backtick, so a line of inline code isn't one.
func opensFence(fence, info string) bool {
	return fence[0] != '`' || !strings.Contains(info, "`")
}

// step reads the next line, and says whether it opens, closes or is in a
// fenced block.
func (f *fence) step(line string) bool {
	if f.open == "" {
		if m := fenceOpen.FindStringSubmatch(line); m != nil && opensFence(m[1], line[len(m[0]):]) {
			f.open = m[1]

			return true
		}

		return false
	}

	if m := fenceClose.FindStringSubmatch(line); m != nil && m[1][0] == f.open[0] && len(m[1]) >= len(f.open) {
		f.open = ""
	}

	return true
}

// block gives the fenced block for a page marker's reference, PATH or
// PATH#NAME, with PATH relative to the page at pageRel.
func (e *embedder) block(pageRel string, line int, ref string) ([]string, error) {
	file, name, _ := strings.Cut(ref, "#")

	fail := func(format string, args ...any) error {
		return &locError{pageRel, line, fmt.Sprintf(format, args...)}
	}

	switch {
	case file == "":
		return nil, fail("snippet %q names no file", ref)
	case strings.Contains(file, `\`):
		return nil, fail("snippet path %q has a \\; write it with /", file)
	case path.IsAbs(file) || filepath.IsAbs(file):
		return nil, fail("snippet path %q is absolute; write it relative to the page", file)
	}

	target := path.Join(path.Dir(pageRel), file)
	if target == ".." || strings.HasPrefix(target, "../") {
		return nil, fail("snippet path %q is outside the root", file)
	}

	lang, ok := language(target)
	if !ok {
		return nil, fail("snippet file %s has no known language", file)
	}

	data, err := e.root.ReadFile(filepath.FromSlash(target))
	if err != nil {
		if pathErr, ok := errors.AsType[*os.PathError](err); ok {
			err = pathErr.Err
		}

		return nil, fail("snippet file %s: %v", file, err)
	}

	regions, err := parseRegions(target, string(data))
	if err != nil {
		return nil, err
	}

	var body []string

	if name == "" {
		body = regions.all
	} else {
		r, ok := regions.named[name]
		if !ok {
			return nil, fail("snippet file %s has no region %q", file, name)
		}

		body = r
	}

	if strings.HasSuffix(target, ".jsonc") {
		body = withoutComments(body)
	}

	return fenced(lang, dedent(body)), nil
}

type regions struct {
	all   []string
	named map[string][]string
}

// parseRegions reads the begin-snippet and end-snippet regions of a file,
// and the file's lines without its marker lines.
func parseRegions(name, data string) (regions, error) {
	r := regions{named: map[string][]string{}}

	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")

	var (
		open      string
		openLine  int
		openLines []string
	)

	for i, line := range lines {
		if m := sourceBegin.FindStringSubmatch(line); m != nil {
			switch {
			case open != "":
				return r, &locError{name, i + 1, fmt.Sprintf("begin-snippet inside region %q, opened on line %d", open, openLine)}
			case !regionName.MatchString(m[1]):
				return r, &locError{name, i + 1, fmt.Sprintf("region name %q isn't of the form [a-z0-9][a-z0-9-]*", m[1])}
			}

			if _, dup := r.named[m[1]]; dup {
				return r, &locError{name, i + 1, fmt.Sprintf("region %q is already defined", m[1])}
			}

			open, openLine, openLines = m[1], i+1, []string{}

			continue
		}

		if sourceEnd.MatchString(line) {
			if open == "" {
				return r, &locError{name, i + 1, "end-snippet with no begin-snippet"}
			}

			r.named[open] = openLines
			open = ""

			continue
		}

		r.all = append(r.all, line)

		if open != "" {
			openLines = append(openLines, line)
		}
	}

	if open != "" {
		return r, &locError{name, openLine, fmt.Sprintf("region %q has no end-snippet", open)}
	}

	return r, nil
}

func language(name string) (string, bool) {
	if lang, ok := languages[path.Base(name)]; ok {
		return lang, true
	}

	lang, ok := languages[path.Ext(name)]

	return lang, ok
}

func withoutComments(lines []string) []string {
	var out []string

	for _, line := range lines {
		if !jsonComment.MatchString(line) {
			out = append(out, line)
		}
	}

	return out
}

// dedent removes the indentation every non-blank line shares, and empties
// blank lines.
func dedent(lines []string) []string {
	prefix := ""
	first := true

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}

		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]

		if first {
			prefix, first = indent, false

			continue
		}

		for !strings.HasPrefix(indent, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}

	out := make([]string, len(lines))

	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			out[i] = strings.TrimPrefix(line, prefix)
		}
	}

	return out
}

// fenced wraps lines in a fence longer than any run of backticks in them.
func fenced(lang string, lines []string) []string {
	longest := 0

	for _, line := range lines {
		for _, run := range backticks.FindAllString(line, -1) {
			longest = max(longest, len(run))
		}
	}

	fence := strings.Repeat("`", max(3, longest+1))

	out := []string{fence + lang}
	out = append(out, lines...)

	return append(out, fence)
}
