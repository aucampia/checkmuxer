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
	// unmeasured is set when no block of the profile gives the count.
	unmeasured bool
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

	// Which way an if went is told from how often its blocks ran.
	if p.mode == "set" {
		return nil, fmt.Errorf("%s: mode set doesn't count: build with -covermode=atomic", profilePath)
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

// gotoLabels returns the names of the labels a goto in file jumps to.
func gotoLabels(file *ast.File) map[string]bool {
	labels := map[string]bool{}

	ast.Inspect(file, func(node ast.Node) bool {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok == token.GOTO {
			labels[n.Label.Name] = true
		}

		return true
	})

	return labels
}

func neverCounted(ast.Stmt) bool { return false }

type measurer struct {
	fset     *token.FileSet
	file     sourceFile
	branches []branch
	// jumped are the statements a goto enters.
	jumped map[ast.Stmt]bool
}

func fileBranches(file sourceFile) ([]branch, error) {
	m := &measurer{fset: token.NewFileSet(), file: file, jumped: map[ast.Stmt]bool{}}

	parsed, err := parser.ParseFile(m.fset, file.name, file.source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	// Generated files aren't rewritten, and aren't ours to cover.
	if ast.IsGenerated(parsed) {
		return nil, nil
	}

	gotos := gotoLabels(parsed)

	ast.Inspect(parsed, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.LabeledStmt:
			if gotos[n.Label.Name] || m.jumped[n] {
				m.jumped[n.Stmt] = true
			}
		case *ast.IfStmt:
			m.ifStmt(n)
		case *ast.SwitchStmt:
			m.switchStmt(n)
		case *ast.TypeSwitchStmt:
			m.clauses(n, n.Switch, n.Body, true, neverCounted)
		case *ast.SelectStmt:
			// Without a default it waits for a case: there is no other way on.
			m.clauses(n, n.Select, n.Body, false, neverCounted)
		case *ast.ForStmt:
			if n.Cond == nil || !isSingle(n.Cond) {
				m.loop(n.For, n.Body)
			}
		case *ast.RangeStmt:
			m.loop(n.For, n.Body)
		}

		return true
	})

	for _, c := range file.conditions {
		m.branches = append(m.branches,
			branch{file: file.name, line: c.line, kind: "cond-true", detail: c.text, count: c.whenTrue},
			branch{file: file.name, line: c.line, kind: "cond-false", detail: c.text, count: c.whenFalse})
	}

	return m.branches, nil
}

// add records a branch, as not measured when no block gave its count.
func (m *measurer) add(pos token.Pos, kind string, count int, measured bool) {
	m.branches = append(m.branches, branch{
		file: m.file.name, line: m.fset.PositionFor(pos, false).Line, kind: kind, count: count, unmeasured: !measured,
	})
}

// ifStmt measures an if of several conditions; one condition's counts say
// which way its if went.
func (m *measurer) ifStmt(n *ast.IfStmt) {
	if isSingle(n.Cond) {
		return
	}

	body, bodyOK := m.firstIn(n.Body.Lbrace, n.Body.Rbrace)
	m.add(n.If, "if-true", body, bodyOK)

	switch other := n.Else.(type) {
	case *ast.BlockStmt:
		count, ok := m.firstIn(other.Lbrace, other.Rbrace)
		m.add(n.If, "if-false", count, ok)
	case *ast.IfStmt:
		count, ok := m.holding(other.If)
		m.add(n.If, "if-false", count, ok)
	default:
		// From the if, not its condition: a function literal between the two
		// ends the block.
		held, ok := m.holding(n.If)
		m.add(n.If, "if-false", held-body, ok && bodyOK)
	}
}

func (m *measurer) switchStmt(n *ast.SwitchStmt) {
	counted := func(clause ast.Stmt) bool {
		c, ok := clause.(*ast.CaseClause)

		return ok && n.Tag == nil && len(c.List) == 1 && isSingle(c.List[0])
	}

	// The cases are tried in order, so none matching is the last one's
	// condition being false.
	last := len(n.Body.List) - 1
	canSkip := last < 0 || !counted(n.Body.List[last])

	m.clauses(n, n.Switch, n.Body, canSkip, counted)
}

// clauses measures each clause but those counted, whose condition's counts
// say whether they were taken.
func (m *measurer) clauses(n ast.Stmt, keyword token.Pos, body *ast.BlockStmt, canSkip bool, counted func(ast.Stmt) bool) {
	total, measured := m.holding(keyword)
	// cover counts what comes before a switch's label, which a goto skips.
	measured = measured && !m.jumped[n]
	sum := 0
	fallenInto := false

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

		// A clause fallen into is entered without its condition.
		covered := counted(stmt) && !fallenInto

		// An execution can then enter two clauses, so what is left of the
		// total doesn't say how often none was.
		fallenInto = fallsThrough(statements)
		if fallenInto {
			canSkip = false
		}

		count, ok := m.firstIn(colon, stmt.End())
		measured = measured && ok
		sum += count

		if !covered {
			m.add(stmt.Pos(), "case", count, ok)
		}
	}

	if canSkip {
		m.add(keyword, "implicit-default", total-sum, measured)
	}
}

// fallsThrough reports whether statements, a clause's, end in a fallthrough,
// which can have labels, and empty statements after it.
func fallsThrough(statements []ast.Stmt) bool {
	for _, stmt := range slices.Backward(statements) {
		for {
			labeled, ok := stmt.(*ast.LabeledStmt)
			if !ok {
				break
			}

			stmt = labeled.Stmt
		}

		if _, ok := stmt.(*ast.EmptyStmt); ok {
			continue
		}

		last, ok := stmt.(*ast.BranchStmt)

		return ok && last.Tok == token.FALLTHROUGH
	}

	return false
}

func (m *measurer) loop(keyword token.Pos, body *ast.BlockStmt) {
	count, ok := m.firstIn(body.Lbrace, body.Rbrace)
	m.add(keyword, "loop-entered", count, ok)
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

// writeReport writes the branches missed and not measured, each package's coverage and the
// total, which it returns.
func writeReport(out io.Writer, branches []branch) summary {
	packages := map[string]*summary{}

	var total summary

	for _, b := range branches {
		if b.unmeasured {
			fmt.Fprintf(out, "%s:%d: %s not measured\n", b.file, b.line, b.kind)

			continue
		}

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
	return 100 * float64(covered) / float64(total)
}
