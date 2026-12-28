package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"hash/crc32"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// helperBranch is a branch counted by helper functions that rewrite adds.
type helperBranch struct {
	line int
	kind string
	// detail is the source of the condition or value.
	detail string
	// The branch's count is that of helper less that of minus, or helper's
	// alone when minus is negative.
	helper, minus int
}

// insertion is text rewrite adds to a line, before the byte column col.
type insertion struct {
	offset int
	line   int
	col    int
	text   string
	// rank orders insertions at one offset.
	rank int
}

type rewritten struct {
	source   []byte
	branches []helperBranch
	// Helper i is on line lines+1+i, past the original's last.
	helpers int
	// stamp is the column where the block of the last helper, which nothing
	// calls, starts. It depends on the source, so it tells whether a profile was
	// made from this one: a profile has only positions and counts.
	stamp      int
	lines      int
	insertions map[int][]insertion
}

// rewrite adds what counts the branches cover doesn't to source, the file at
// path.
// Lines stay where they are, and cover sees no other statements than the
// source's. No types are needed.
//
// A condition calls one helper when it is true and another when it is false.
// The comparisons are untyped booleans, so the result keeps cond's type:
//
//	((cond) && _bcH1() == 0 || _bcH2() == 0)
//
// A tagless switch's case can be of another type that compares with true, such
// as any, so it is compared, as the switch does:
//
//	((cond) == true && _bcH1() == 0 || _bcH2() == 0)
//
// A switch compares its tag with one value after another until one is equal, so
// a probe, which none is equal to, counts how often the values before it
// weren't:
//
//	case _bcP1(), 1, _bcP2(), 2, _bcP3():
//
// A loop has comments put around it, which finishLoops makes statements of once
// cover has read the file.
func rewrite(path string, source []byte) (*rewritten, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, path, source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	if !bytes.HasSuffix(source, []byte("\n")) {
		source = append(slices.Clip(source), '\n')
	}

	w := &rewriter{
		fset:   fset,
		source: source,
		// Helpers of one package's files mustn't share names.
		id:          fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Base(path))))[:8],
		unevaluated: map[ast.Node]bool{},
		labels:      map[ast.Stmt]token.Pos{},
		jumped:      findJumped(file),
	}

	if !ast.IsGenerated(file) {
		ast.Inspect(file, w.visit)

		padding := strings.Repeat(" ", int(crc32.ChecksumIEEE(source)%4096))
		w.helper("S", "int {"+padding+" return 0 }")
	}

	return w.result(), nil
}

type rewriter struct {
	fset       *token.FileSet
	source     []byte
	id         string
	branches   []helperBranch
	insertions []insertion
	helpers    []string
	// rank is that of the last wrapping, which grows inwards.
	rank int
	// unevaluated are the operators markOperators marked.
	unevaluated map[ast.Node]bool
	// labels are where the labels of labelled statements start.
	labels map[ast.Stmt]token.Pos
	jumped map[ast.Stmt]bool
}

func (w *rewriter) result() *rewritten {
	slices.SortStableFunc(w.insertions, func(a, b insertion) int {
		return cmp.Or(cmp.Compare(a.offset, b.offset), cmp.Compare(a.rank, b.rank))
	})

	r := &rewritten{
		branches:   w.branches,
		helpers:    len(w.helpers),
		lines:      bytes.Count(w.source, []byte("\n")),
		insertions: map[int][]insertion{},
	}

	var (
		buf  bytes.Buffer
		last int
	)

	for _, ins := range w.insertions {
		buf.Write(w.source[last:ins.offset])
		buf.WriteString(ins.text)
		last = ins.offset
		r.insertions[ins.line] = append(r.insertions[ins.line], ins)
	}

	buf.Write(w.source[last:])
	buf.WriteString(strings.Join(w.helpers, ""))

	if len(w.helpers) > 0 {
		r.stamp = strings.Index(w.helpers[len(w.helpers)-1], "return") + 1
		fmt.Fprintf(&buf, "type _bcNever%s struct{}\n", w.id)
	}

	r.source = buf.Bytes()

	return r
}

// originalColumn maps a column of the rewritten source back to the original.
func (r *rewritten) originalColumn(line, col int) int {
	added := 0

	for _, ins := range r.insertions[line] {
		start := ins.col + added
		if col < start+len(ins.text) {
			return min(col-added, ins.col)
		}

		added += len(ins.text)
	}

	return col - added
}

func (w *rewriter) visit(node ast.Node) bool {
	if w.unevaluated[node] {
		return true
	}

	switch n := node.(type) {
	case *ast.FuncDecl:
		return !isBlank(n)
	case *ast.GenDecl:
		// A call isn't allowed in a constant.
		return n.Tok != token.CONST
	case *ast.ArrayType:
		return false
	case *ast.CallExpr:
		if f, ok := n.Fun.(*ast.Ident); ok && (f.Name == "len" || f.Name == "cap") {
			for _, arg := range n.Args {
				markOperators(arg, w.unevaluated)
			}
		}
	case *ast.BinaryExpr:
		if n.Op == token.LAND || n.Op == token.LOR {
			w.operand(n.X)
			w.operand(n.Y)
		}
	case *ast.UnaryExpr:
		if n.Op == token.NOT {
			w.operand(n.X)
		}
	case *ast.IfStmt:
		w.operand(n.Cond)

		if !isSingle(n.Cond) {
			w.condition(n.Cond, n.If, "if", "", "")
		}
	case *ast.LabeledStmt:
		start, ok := w.labels[n]
		if !ok {
			start = n.Pos()
		}

		w.labels[n.Stmt] = start
	case *ast.ForStmt:
		if n.Cond != nil {
			w.operand(n.Cond)
			w.loop(n, n.For, n.Body)
		}
	case *ast.RangeStmt:
		markOperators(n.X, w.unevaluated)
		w.loop(n, n.For, n.Body)
	case *ast.SwitchStmt:
		if n.Tag == nil {
			w.taglessCases(n)
		} else {
			w.tagCases(n)
		}
	}

	return true
}

// operand wraps e, unless its own operands are wrapped.
func (w *rewriter) operand(e ast.Expr) {
	if !isCompound(e) {
		w.condition(e, e.Pos(), "cond", w.text(e), "")
	}
}

// condition wraps e to count kind-true and kind-false, at the line of at.
func (w *rewriter) condition(e ast.Expr, at token.Pos, kind, detail, compare string) {
	whenTrue, whenFalse := w.helper("H", "int { return 0 }"), w.helper("H", "int { return 1 }")
	line := w.line(at)

	w.branches = append(w.branches,
		helperBranch{line, kind + "-true", detail, whenTrue, -1},
		helperBranch{line, kind + "-false", detail, whenFalse, -1})
	w.wrap(e.Pos(), "((", e.End(), fmt.Sprintf(")%s && %s == 0 || %s == 0)", compare, w.call("H", whenTrue), w.call("H", whenFalse)))
}

func (w *rewriter) taglessCases(n *ast.SwitchStmt) {
	for _, value := range caseValues(n) {
		// One negated is counted by what it negates.
		if !isCompound(value) || !isSingle(value) {
			w.condition(value, value.Pos(), "cond", w.text(value), " == true")
		}
	}
}

func (w *rewriter) tagCases(n *ast.SwitchStmt) {
	noMatch := probesNoMatch(n)
	fallsOn := false

	for i, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		fallenInto := fallsOn
		fallsOn = fallsThrough(clause.Body)

		if len(clause.List) == 0 {
			continue
		}

		values := clause.List
		last := values[len(values)-1]

		// The count of a clause of one value is the value's, unless it is fallen into.
		if len(values) > 1 || fallenInto && !onlyNil(n) {
			before := w.probe()
			w.wrap(values[0].Pos(), w.call("P", before)+", ", values[0].Pos(), "")

			for _, value := range values {
				after := w.probe()
				w.branches = append(w.branches, helperBranch{w.line(value.Pos()), "case-value", w.text(value), before, after})
				w.wrap(value.Pos(), "", value.End(), ", "+w.call("P", after))
				before = after
			}

			if noMatch && i == len(n.Body.List)-1 {
				w.branches = append(w.branches, helperBranch{w.line(n.Switch), implicitDefault, "", before, -1})
			}
		} else if noMatch && i == len(n.Body.List)-1 {
			after := w.probe()
			w.branches = append(w.branches, helperBranch{w.line(n.Switch), implicitDefault, "", after, -1})
			w.wrap(last.Pos(), "", last.End(), ", "+w.call("P", after))
		}
	}
}

// loop marks a loop that can be skipped, unless a goto enters it, which
// couldn't enter the block finishLoops puts it in.
func (w *rewriter) loop(n ast.Stmt, keyword token.Pos, body *ast.BlockStmt) {
	if w.jumped[n] {
		return
	}

	start, ok := w.labels[n]
	if !ok {
		start = keyword
	}

	skipped := w.helper("H", "int { return 0 }")
	w.branches = append(w.branches, helperBranch{w.line(keyword), loopSkipped, "", skipped, -1})
	w.wrap(start, w.marker("A", skipped), n.End(), w.marker("C", skipped))
	w.wrap(body.Lbrace+1, w.marker("B", skipped), body.Lbrace+1, "")
}

func (w *rewriter) marker(at string, helper int) string {
	return fmt.Sprintf("/*_bc%s%s_%d*/", at, w.id, helper)
}

var loopMarker = regexp.MustCompile(`/\*_bc([ABC])([0-9a-f]{8}_\d+)\*/`)

// finishLoops has each loop marked in source, as cover wrote it, call its
// helper when it ends without its body having run.
func finishLoops(source string) string {
	return loopMarker.ReplaceAllStringFunc(source, func(marker string) string {
		m := loopMarker.FindStringSubmatch(marker)

		switch m[1] {
		case "A":
			return "{ _bcEntered" + m[2] + " := false; "
		case "B":
			return "_bcEntered" + m[2] + " = true; "
		default:
			return "; if !_bcEntered" + m[2] + " { _bcH" + m[2] + "() } }"
		}
	})
}

func (w *rewriter) probe() int {
	return w.helper("P", fmt.Sprintf("any { return _bcNever%s{} }", w.id))
}

// helper adds a function, on a line of its own, whose calls cover counts.
func (w *rewriter) helper(kind, result string) int {
	i := len(w.helpers)
	w.helpers = append(w.helpers, fmt.Sprintf("func %s %s\n", w.call(kind, i), result))

	return i
}

func (w *rewriter) call(kind string, helper int) string {
	return fmt.Sprintf("_bc%s%s_%d()", kind, w.id, helper)
}

// wrap adds before at start and after at end. What is wrapped first is outside
// of what is wrapped later at the same place.
func (w *rewriter) wrap(start token.Pos, before string, end token.Pos, after string) {
	w.rank++

	for _, add := range []struct {
		pos  token.Pos
		text string
		rank int
	}{{start, before, w.rank}, {end, after, -w.rank}} {
		if add.text != "" {
			p := w.fset.PositionFor(add.pos, false)
			w.insertions = append(w.insertions, insertion{p.Offset, p.Line, p.Column, add.text, add.rank})
		}
	}
}

func (w *rewriter) line(pos token.Pos) int { return w.fset.PositionFor(pos, false).Line }

func (w *rewriter) text(e ast.Expr) string {
	return string(w.source[w.fset.PositionFor(e.Pos(), false).Offset:w.fset.PositionFor(e.End(), false).Offset])
}

func caseValues(n *ast.SwitchStmt) []ast.Expr {
	var values []ast.Expr

	for _, stmt := range n.Body.List {
		if clause, ok := stmt.(*ast.CaseClause); ok {
			values = append(values, clause.List...)
		}
	}

	return values
}

// probesNoMatch reports whether a probe after a tagged switch's last value
// counts how often none matched.
func probesNoMatch(n *ast.SwitchStmt) bool {
	return !hasDefault(n.Body) && len(caseValues(n)) > 0 && !onlyNil(n)
}

// onlyNil reports whether nil is a tagged switch's only value. What it compares
// can then be of a type that compares with nothing else, such as a func, so it
// can't have a probe.
func onlyNil(n *ast.SwitchStmt) bool {
	values := caseValues(n)
	if len(values) != 1 {
		return false
	}

	only, ok := ast.Unparen(values[0]).(*ast.Ident)

	return ok && only.Name == "nil"
}

// isBlank reports whether n is named _, so that nothing can call it, and cover
// leaves it out.
func isBlank(n *ast.FuncDecl) bool { return n.Name.Name == "_" }

func hasDefault(body *ast.BlockStmt) bool {
	return slices.ContainsFunc(body.List, func(stmt ast.Stmt) bool {
		clause, ok := stmt.(*ast.CaseClause)

		return ok && clause.List == nil
	})
}

// findJumped returns the statements a goto in file enters.
func findJumped(file *ast.File) map[ast.Stmt]bool {
	jumped := map[ast.Stmt]bool{}

	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncDecl:
			if n.Body != nil {
				markJumped(n.Body, jumped)
			}
		case *ast.FuncLit:
			markJumped(n.Body, jumped)
		}

		return true
	})

	return jumped
}

// markJumped marks the statements a goto in body, a function's, enters. Labels
// are the function's own, so the function literals in it are left out.
func markJumped(body *ast.BlockStmt, jumped map[ast.Stmt]bool) {
	gotos := map[string]bool{}

	inspect := func(visit func(ast.Node)) {
		ast.Inspect(body, func(node ast.Node) bool {
			if _, ok := node.(*ast.FuncLit); ok {
				return false
			}

			visit(node)

			return true
		})
	}

	inspect(func(node ast.Node) {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok == token.GOTO {
			gotos[n.Label.Name] = true
		}
	})
	inspect(func(node ast.Node) {
		if n, ok := node.(*ast.LabeledStmt); ok && (gotos[n.Label.Name] || jumped[n]) {
			jumped[n.Stmt] = true
		}
	})
}

// markOperators marks the boolean operators of e, the argument of a len or cap
// or what a range is over. Go doesn't evaluate an array there, and takes its
// length as a constant, unless e has a call in it, as wrapping adds. The bodies
// of function literals are no part of that.
func markOperators(e ast.Expr, marked map[ast.Node]bool) {
	ast.Inspect(e, func(node ast.Node) bool {
		switch node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.BinaryExpr, *ast.UnaryExpr:
			marked[node] = true
		}

		return true
	})
}

// isSingle reports whether e is one condition, negated or not, so that its
// counts say how often e was true and false.
func isSingle(e ast.Expr) bool {
	for {
		e = ast.Unparen(e)

		not, ok := e.(*ast.UnaryExpr)
		if !ok || not.Op != token.NOT {
			return !isCompound(e)
		}

		e = not.X
	}
}

// isCompound reports whether e is made of conditions that are wrapped
// themselves.
func isCompound(e ast.Expr) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.BinaryExpr:
		return x.Op == token.LAND || x.Op == token.LOR
	case *ast.UnaryExpr:
		return x.Op == token.NOT
	}

	return false
}
