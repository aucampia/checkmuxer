package main

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

type branch struct {
	file string
	line int
	kind string
	// detail is the condition's source, for a cond branch.
	detail string
	count  int
}

func readExclusions(configPath string) ([]*regexp.Regexp, error) {
	if configPath == "" {
		return nil, nil
	}

	data, err := os.ReadFile(filepath.Clean(configPath))
	if err != nil {
		return nil, err
	}

	var config struct {
		Exclude struct {
			Paths []string `yaml:"paths"`
		} `yaml:"exclude"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath, err)
	}

	excluded := make([]*regexp.Regexp, 0, len(config.Exclude.Paths))

	for _, pattern := range config.Exclude.Paths {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", configPath, err)
		}

		excluded = append(excluded, re)
	}

	return excluded, nil
}

// measure returns every branch of the files in the profile but those
// excluded, sorted.
func measure(root, profilePath string, excluded []*regexp.Regexp) ([]branch, error) {
	p, err := readProfile(root, profilePath)
	if err != nil {
		return nil, err
	}

	var branches []branch

	for _, file := range p.files {
		if slices.ContainsFunc(excluded, func(re *regexp.Regexp) bool { return re.MatchString(file.name) }) {
			continue
		}

		found, err := fileBranches(file)
		if err != nil {
			return nil, err
		}

		branches = append(branches, found...)
	}

	slices.SortStableFunc(branches, func(a, b branch) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})

	return branches, nil
}

type measurer struct {
	fset     *token.FileSet
	file     sourceFile
	branches []branch
}

func fileBranches(file sourceFile) ([]branch, error) {
	m := &measurer{fset: token.NewFileSet(), file: file}

	parsed, err := parser.ParseFile(m.fset, file.name, file.source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	// Generated files aren't rewritten, and aren't ours to cover.
	if ast.IsGenerated(parsed) {
		return nil, nil
	}

	ast.Inspect(parsed, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.IfStmt:
			m.ifStmt(n)
		case *ast.SwitchStmt:
			m.clauses(n.Switch, n.Body, true)
		case *ast.TypeSwitchStmt:
			m.clauses(n.Switch, n.Body, true)
		case *ast.SelectStmt:
			// Without a default it waits for a case: there is no other way on.
			m.clauses(n.Select, n.Body, false)
		case *ast.ForStmt:
			m.loop(n.For, n.Body)
		case *ast.RangeStmt:
			m.loop(n.For, n.Body)
		}

		return true
	})

	for _, c := range file.conditions {
		m.branches = append(m.branches,
			branch{file.name, c.line, "cond-true", c.text, c.whenTrue},
			branch{file.name, c.line, "cond-false", c.text, c.whenFalse})
	}

	return m.branches, nil
}

func (m *measurer) add(pos token.Pos, kind string, count int) {
	m.branches = append(m.branches, branch{
		file: m.file.name, line: m.fset.PositionFor(pos, false).Line, kind: kind, count: count,
	})
}

// A branch whose count no block gives isn't measured.
func (m *measurer) ifStmt(n *ast.IfStmt) {
	body, ok := m.firstIn(n.Body.Lbrace, n.Body.Rbrace)
	if !ok {
		return
	}

	m.add(n.If, "if-true", body)

	switch other := n.Else.(type) {
	case nil:
		if held, ok := m.holding(n.Cond.Pos()); ok {
			m.add(n.If, "if-false", held-body)
		}
	case *ast.BlockStmt:
		if count, ok := m.firstIn(other.Lbrace, other.Rbrace); ok {
			m.add(n.If, "if-false", count)
		}
	case *ast.IfStmt:
		if count, ok := m.holding(other.Cond.Pos()); ok {
			m.add(n.If, "if-false", count)
		}
	}
}

func (m *measurer) clauses(keyword token.Pos, body *ast.BlockStmt, canSkip bool) {
	total, measured := m.holding(keyword)
	sum := 0

	for _, stmt := range body.List {
		var (
			colon      token.Pos
			statements []ast.Stmt
		)

		switch c := stmt.(type) {
		case *ast.CaseClause:
			colon, statements = c.Colon, c.Body
			if c.List == nil {
				canSkip = false
			}
		case *ast.CommClause:
			colon, statements = c.Colon, c.Body
		}

		if len(statements) > 0 {
			if last, ok := statements[len(statements)-1].(*ast.BranchStmt); ok && last.Tok == token.FALLTHROUGH {
				canSkip = false
			}
		}

		count, ok := m.firstIn(colon, stmt.End())
		if !ok {
			measured = false

			continue
		}

		sum += count

		m.add(stmt.Pos(), "case", count)
	}

	if canSkip && measured {
		m.add(keyword, "implicit-default", total-sum)
	}
}

func (m *measurer) loop(keyword token.Pos, body *ast.BlockStmt) {
	if count, ok := m.firstIn(body.Lbrace, body.Rbrace); ok {
		m.add(keyword, "loop-entered", count)
	}
}

type position struct{ line, col int }

func comparePositions(a, b position) int {
	return cmp.Or(cmp.Compare(a.line, b.line), cmp.Compare(a.col, b.col))
}

func (m *measurer) position(pos token.Pos) position {
	p := m.fset.PositionFor(pos, false)

	return position{p.Line, p.Column}
}

// holding returns the count of the innermost block that pos is in.
func (m *measurer) holding(pos token.Pos) (int, bool) {
	at := m.position(pos)
	found, count := false, 0

	var latest position

	for _, b := range m.file.blocks {
		start, end := position{b.StartLine, b.StartCol}, position{b.EndLine, b.EndCol}
		if comparePositions(start, at) <= 0 && comparePositions(at, end) < 0 && (!found || comparePositions(start, latest) > 0) {
			found, count, latest = true, b.Count, start
		}
	}

	return count, found
}

// firstIn returns the count of the first block to start from lowest to
// highest, where the code between them is entered. An empty body or clause has
// a block of no statements there.
func (m *measurer) firstIn(lowest, highest token.Pos) (int, bool) {
	low, high := m.position(lowest), m.position(highest)
	found, count := false, 0

	var earliest position

	for _, b := range m.file.blocks {
		start := position{b.StartLine, b.StartCol}
		if comparePositions(low, start) <= 0 && comparePositions(start, high) <= 0 && (!found || comparePositions(start, earliest) < 0) {
			found, count, earliest = true, b.Count, start
		}
	}

	return count, found
}

// writeReport writes the missed branches, each package's coverage and the
// total, which it returns.
func writeReport(out io.Writer, branches []branch) summary {
	packages := map[string]*summary{}

	var total summary

	for _, b := range branches {
		dir := path.Dir(b.file)
		if packages[dir] == nil {
			packages[dir] = &summary{}
		}

		packages[dir].Total++
		total.Total++

		if b.count > 0 {
			packages[dir].Covered++
			total.Covered++

			continue
		}

		detail := ""
		if b.detail != "" {
			detail = " (" + b.detail + ")"
		}

		fmt.Fprintf(out, "%s:%d: %s%s never taken\n", b.file, b.line, b.kind, detail)
	}

	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		s := packages[dir]
		fmt.Fprintf(out, "%5.1f%% (%d/%d) %s\n", percent(s.Covered, s.Total), s.Covered, s.Total, dir)
	}

	total.Percent = percent(total.Covered, total.Total)
	fmt.Fprintf(out, "Total branch coverage: %.1f%% (%d/%d)\n", total.Percent, total.Covered, total.Total)

	return total
}

func percent(covered, total int) float64 {
	if total == 0 {
		return 100
	}

	return 100 * float64(covered) / float64(total)
}
