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
	"strings"

	"go.yaml.in/yaml/v3"
)

type branch struct {
	file string
	line int
	kind string
	// detail is the source of the condition, value or type, if it is of one.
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

	// Some branches are told from the difference of two counts.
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

type measurer struct {
	fset     *token.FileSet
	file     sourceFile
	branches []branch
}

func fileBranches(file sourceFile) ([]branch, error) {
	fset := token.NewFileSet()

	parsed, err := parser.ParseFile(fset, file.name, file.source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	// Generated files aren't rewritten, and aren't ours to cover.
	if ast.IsGenerated(parsed) {
		return nil, nil
	}

	m := &measurer{fset: fset, file: file, branches: file.branches}

	ast.Inspect(parsed, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncDecl:
			return !isBlank(n)
		case *ast.SwitchStmt:
			m.clauses(n.Body, func(c *ast.CaseClause) bool { return n.Tag == nil || len(c.List) > 1 && !onlyNil(n) })
		case *ast.TypeSwitchStmt:
			m.clauses(n.Body, func(c *ast.CaseClause) bool { return len(c.List) > 1 && !namesBound(n, c) })
		case *ast.SelectStmt:
			m.clauses(n.Body, nil)
		case *ast.ForStmt:
			// The counts of a single condition say whether the body ran.
			if n.Cond == nil || !isSingle(n.Cond) {
				m.loop(n.For, n.Body)
			}
		case *ast.RangeStmt:
			m.loop(n.For, n.Body)
		}

		return true
	})

	return m.branches, nil
}

// add records a branch, as not measured when no block gave its count.
func (m *measurer) add(pos token.Pos, kind string, count int, measured bool) {
	m.branches = append(m.branches, branch{
		file: m.file.name, line: m.fset.PositionFor(pos, false).Line, kind: kind, count: count, unmeasured: !measured,
	})
}

// clauses measures each clause but those counted, whose values' or
// types' counts say whether they were taken.
func (m *measurer) clauses(body *ast.BlockStmt, counted func(*ast.CaseClause) bool) {
	fallenInto := false

	for _, stmt := range body.List {
		var colon token.Pos

		covered := false

		switch c := stmt.(type) {
		case *ast.CaseClause:
			colon = c.Colon
			// A clause fallen into is entered without its values.
			covered = c.List != nil && counted(c) && !fallenInto
			fallenInto = fallsThrough(c.Body)
		case *ast.CommClause:
			colon = c.Colon
		}

		if !covered {
			count, ok := m.firstIn(colon, stmt.End())
			m.add(stmt.Pos(), "case", count, ok)
		}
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

// loop measures whether a loop's body ran.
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
		detail := ""
		if b.detail != "" {
			// On one line, however many the source has it on.
			detail = " (" + strings.Join(strings.Fields(b.detail), " ") + ")"
		}

		if b.unmeasured {
			fmt.Fprintf(out, "%s:%d: %s%s not measured\n", b.file, b.line, b.kind, detail)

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

		fmt.Fprintf(out, "%s:%d: %s%s never taken\n", b.file, b.line, b.kind, detail)
	}

	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		s := packages[dir]
		fmt.Fprintf(out, "%5.1f%% (%d/%d) %s\n", roundDown(s), s.Covered, s.Total, dir)
	}

	total.Percent = percent(total.Covered, total.Total)
	fmt.Fprintf(out, "Total branch coverage: %.1f%% (%d/%d)\n", roundDown(&total), total.Covered, total.Total)

	return total
}

// roundDown returns s's percentage to one decimal, never up, so that one below a
// threshold doesn't look as if it reached it.
func roundDown(s *summary) float64 {
	if s.Total == 0 {
		return 0
	}

	return float64(1000*s.Covered/s.Total) / 10
}

func percent(covered, total int) float64 {
	if total == 0 {
		return 0
	}

	return 100 * float64(covered) / float64(total)
}
