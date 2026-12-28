package main

import (
	"bytes"
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/scanner"
	"go/token"
	"go/types"
	"hash/crc32"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/exp/typeparams"
	"golang.org/x/tools/go/types/typeutil"
)

// insertion is text rewriting adds to a line, before the byte column Col.
type insertion struct {
	Line int `json:"line"`
	Col  int `json:"col"`
	// Size is that of the text.
	Size int `json:"size"`

	offset int
	text   string
	// rank orders insertions at one offset.
	rank int
}

// planFile adds what counts the branches cover doesn't to source, that of file.
// Lines stay where they are, and cover sees no other statements than the
// source's.
//
// A condition calls one helper when it is true and another when it is false.
// The comparisons are untyped booleans, so the result keeps cond's type:
//
//	((cond) && _bcH1() == (struct{}{}) || _bcH2() != (struct{}{}))
//
// A tagless switch's case can be of another type that compares with true, such
// as any, so it is compared, as the switch does:
//
//	((cond) == (0 == 0) && _bcH1() == (struct{}{}) || _bcH2() != (struct{}{}))
//
// A switch compares its tag with one value after another until one is equal, so
// a probe, which none is equal to, counts how often the values before it
// weren't:
//
//	case _bcP1(), 1, _bcP2(), 2:
//
// What cover would count as statements goes in comments, which finishMarkers
// makes code of once cover has read the file. A switch without a default gets
// one, a clause of several types a type switch of its own, and a loop a block
// that knows whether its body ran:
//
//	default: _bcH1()
//	case int, string: switch interface{}(v).(type) { case int: _bcH2(); case string: _bcH3() }
//	{ entered := 0 != 0; for cond { entered = 0 == 0; ... }; if !entered { _bcH4() } }
//
// The code added names nothing predeclared, as the source can shadow that.
func planFile(fset *token.FileSet, file *ast.File, source []byte, info *types.Info) (*filePlan, error) {
	planned := &filePlan{
		Path: fset.PositionFor(file.FileStart, false).Filename,
		Hash: hash(source),
	}

	if ast.IsGenerated(file) {
		return planned, nil
	}

	if at := lineDirective(fset, file); at != "" {
		return nil, fmt.Errorf("%s: a line directive has cover name another file, which can't be measured", at)
	}

	if !bytes.HasSuffix(source, []byte("\n")) {
		source = append(slices.Clip(source), '\n')
	}

	w := &rewriter{
		fset:   fset,
		info:   info,
		source: source,
		// Helpers of one package's files mustn't share names.
		id:      hash([]byte(filepath.Base(planned.Path)))[:8],
		skipped: map[ast.Node]bool{},
		labels:  map[ast.Stmt]token.Pos{},
		targets: gotoTargets(file, info),
		entered: map[ast.Stmt]*ast.Ident{},
	}

	ast.Inspect(file, w.visit)
	w.finish(planned)

	return planned, nil
}

// called is the result type and body of a helper that is only counted.
const called = "struct{} { return struct{}{} }"

type rewriter struct {
	fset       *token.FileSet
	info       *types.Info
	source     []byte
	id         string
	branches   []plannedBranch
	insertions []insertion
	helpers    []string
	// rank is that of the last wrapping, which grows inwards.
	rank int
	// skipped are what a range is over that Go doesn't evaluate.
	skipped map[ast.Node]bool
	// labels are where the labels of labelled statements start, but for those up
	// to the last that a goto names.
	labels map[ast.Stmt]token.Pos
	// targets are the labels that a goto names.
	targets map[types.Object]bool
	// entered has the label of each statement whose own label a goto names.
	entered map[ast.Stmt]*ast.Ident
}

func (w *rewriter) finish(planned *filePlan) {
	slices.SortStableFunc(w.insertions, func(a, b insertion) int {
		return cmp.Or(cmp.Compare(a.offset, b.offset), cmp.Compare(a.rank, b.rank))
	})

	var (
		buf  bytes.Buffer
		last int
	)

	for _, ins := range w.insertions {
		buf.Write(w.source[last:ins.offset])
		buf.WriteString(ins.text)
		last = ins.offset
	}

	buf.Write(w.source[last:])
	buf.WriteString(strings.Join(w.helpers, ""))

	sum := crc32.ChecksumIEEE(buf.Bytes())
	stamp := fmt.Sprintf("func _bcS%s() struct{} {%*sreturn struct{}{}%*s}\n", w.id, 1+sum%4096, "", 1+sum>>12%4096, "")
	buf.WriteString(stamp)
	fmt.Fprintf(&buf, "type _bcNever%s struct{}\n", w.id)

	planned.Rewritten = buf.Bytes()
	planned.Lines = bytes.Count(w.source, []byte("\n"))
	planned.Helpers = len(w.helpers) + 1
	// A block ends after its function's brace.
	planned.Stamp = [2]int{strings.Index(stamp, "return") + 1, strings.LastIndex(stamp, "}") + 2}
	planned.Insertions = w.insertions
	planned.Branches = w.branches
}

func (w *rewriter) visit(node ast.Node) bool {
	if w.skipped[node] {
		return false
	}

	// Go works out a constant as it builds, and can need it to be one.
	if e, ok := node.(ast.Expr); ok && w.constant(e) != nil {
		return false
	}

	switch n := node.(type) {
	case *ast.FuncDecl:
		// Nothing can call it, and cover leaves it out.
		return n.Name.Name != "_"
	case *ast.CallExpr:
		return !w.isUnevaluatedCall(n)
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

		if !isSingle(n.Cond) && w.constant(n.Cond) == nil {
			w.condition(n.Cond, n.If, "if", "", "")
		}
	case *ast.LabeledStmt:
		w.label(n)
	case *ast.ForStmt:
		w.forLoop(n)
	case *ast.RangeStmt:
		w.rangeLoop(n)
	case *ast.SwitchStmt:
		if n.Tag == nil {
			w.taglessCases(n)
		} else {
			w.tagCases(n)
		}
	case *ast.TypeSwitchStmt:
		w.typeCases(n)
	case *ast.SelectStmt:
		for _, stmt := range n.Body.List {
			if clause, ok := stmt.(*ast.CommClause); ok {
				w.block(clause.Pos(), "case", clause.Colon, clause.End())
			}
		}
	}

	return true
}

// constant returns e's value when it is a constant, and nil when it isn't.
func (w *rewriter) constant(e ast.Expr) constant.Value { return w.info.Types[e].Value }

// isUnevaluatedCall reports whether n is of one of those in unsafe that don't
// evaluate their argument. That isn't a constant when its type is a type
// parameter's.
func (w *rewriter) isUnevaluatedCall(n *ast.CallExpr) bool {
	builtin, ok := typeutil.Callee(w.info, n).(*types.Builtin)

	return ok && slices.Contains([]string{"Sizeof", "Alignof", "Offsetof"}, builtin.Name())
}

// block records a branch that is taken when the first of cover's blocks that
// start from first to last is.
func (w *rewriter) block(at token.Pos, kind string, first, last token.Pos) {
	w.branches = append(w.branches, plannedBranch{
		Line: w.line(at), Kind: kind, Helper: -1, Minus: -1, Block: &span{w.position(first), w.position(last)},
	})
}

// counted records a branch that helper counts, less what minus does when that
// isn't negative.
func (w *rewriter) counted(at token.Pos, kind, detail string, helper, minus int) {
	w.branches = append(w.branches, plannedBranch{Line: w.line(at), Kind: kind, Detail: detail, Helper: helper, Minus: minus})
}

// operand wraps e, unless its own operands are wrapped or it is a constant.
func (w *rewriter) operand(e ast.Expr) {
	if !isCompound(e) && w.constant(e) == nil {
		w.condition(e, e.Pos(), "cond", w.text(e), "")
	}
}

// condition wraps e to count kind-true and kind-false, at the line of at.
func (w *rewriter) condition(e ast.Expr, at token.Pos, kind, detail, compare string) {
	whenTrue, whenFalse := w.helper("H", called), w.helper("H", called)

	w.counted(at, kind+"-true", detail, whenTrue, -1)
	w.counted(at, kind+"-false", detail, whenFalse, -1)
	w.wrap(e.Pos(), "((", e.End(), fmt.Sprintf(")%s && %s == (struct{}{}) || %s != (struct{}{}))",
		compare, w.call("H", whenTrue), w.call("H", whenFalse)))
}

func (w *rewriter) taglessCases(n *ast.SwitchStmt) {
	fallsOn := false

	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		isConstant := func(value ast.Expr) bool { return w.constant(value) != nil }
		isTrue := func(value ast.Expr) bool { return isConstant(value) && constant.BoolVal(w.constant(value)) }

		fallenInto := fallsOn
		// Nothing gets to a clause whose values are all false as it is built.
		reachable := len(clause.List) == 0 || fallenInto ||
			slices.ContainsFunc(clause.List, func(value ast.Expr) bool { return !isConstant(value) || isTrue(value) })
		fallsOn = reachable && fallsThrough(clause.Body)

		// Its other values' counts say whether it was taken.
		if len(clause.List) == 0 || fallenInto || slices.ContainsFunc(clause.List, isTrue) {
			w.block(clause.Pos(), "case", clause.Colon, clause.End())
		}

		for _, value := range clause.List {
			// One negated is counted by what it negates.
			if !isConstant(value) && (!isCompound(value) || !isSingle(value)) {
				w.condition(value, value.Pos(), "cond", w.text(value), " == (0 == 0)")
			}
		}
	}

	// The last value of any other says whether none matched.
	if len(n.Body.List) == 0 {
		w.noMatch(n.Switch, n.Body)
	}
}

func (w *rewriter) tagCases(n *ast.SwitchStmt) {
	// A func, a map or a slice compares with nothing but nil, so not with a probe.
	comparesWithProbe := types.Comparable(w.info.TypeOf(n.Tag))
	fallsOn := false

	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		fallenInto := fallsOn
		fallsOn = fallsThrough(clause.Body)

		values := clause.List
		probed := comparesWithProbe && (len(values) > 1 || len(values) == 1 && fallenInto)

		// The count of a clause of one value is the value's, unless it is fallen into.
		if !probed || fallenInto {
			w.block(clause.Pos(), "case", clause.Colon, clause.End())
		}

		if probed {
			before := w.probe()
			w.wrap(values[0].Pos(), w.call("P", before)+", ", values[0].Pos(), "")

			for _, value := range values {
				after := w.probe()
				w.counted(value.Pos(), "case-value", w.text(value), before, after)
				w.wrap(value.Pos(), "", value.End(), ", "+w.call("P", after))
				before = after
			}
		}
	}

	w.noMatch(n.Switch, n.Body)
}

// typeCases has each clause of several types find which it was. The variable the
// switch binds can have the name of one of the types, so it gets another, and
// each clause sets its own once the types have been looked at.
func (w *rewriter) typeCases(n *ast.TypeSwitchStmt) {
	severalTypes := func(stmt ast.Stmt) bool {
		clause, ok := stmt.(*ast.CaseClause)

		return ok && len(clause.List) > 1
	}

	bound, set := "_bcV"+w.id, ""

	if slices.ContainsFunc(n.Body.List, severalTypes) {
		if assign, ok := n.Assign.(*ast.AssignStmt); ok {
			name := w.text(assign.Lhs[0])
			w.wrap(assign.Pos(), "", assign.Lhs[0].End(), w.marker(bound))
			bound = name + bound
			set = fmt.Sprintf("%s := %s; _ = %s; ", name, bound, name)
		} else {
			w.wrap(n.Assign.Pos(), w.marker(bound+" := "), n.Assign.Pos(), "")
		}
	}

	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		if !severalTypes(clause) {
			w.block(clause.Pos(), "case", clause.Colon, clause.End())
			w.wrap(clause.Colon+1, w.markerIf(set), clause.Colon+1, "")

			continue
		}

		var cases strings.Builder

		for _, t := range clause.List {
			matched := w.helper("H", called)
			w.counted(t.Pos(), "case-type", w.text(t), matched, -1)
			fmt.Fprintf(&cases, "case %s: %s; ", oneLine(w.text(t)), w.call("H", matched))
		}

		w.wrap(clause.Colon+1, w.marker(fmt.Sprintf("switch interface{}(%s).(type) { %s}; %s", bound, &cases, set)), clause.Colon+1, "")
	}

	w.noMatch(n.Switch, n.Body)
}

// noMatch adds a default to a switch that has none.
func (w *rewriter) noMatch(keyword token.Pos, body *ast.BlockStmt) {
	if hasDefault(body) {
		return
	}

	none := w.helper("H", called)
	w.counted(keyword, "implicit-default", "", none, -1)

	code := "default: " + w.call("H", none) + " "
	if len(body.List) > 0 {
		// Ends a last statement on the same line.
		code = "; " + code
	}

	w.wrap(body.Rbrace, w.marker(code), body.Rbrace, "")
}

func (w *rewriter) label(n *ast.LabeledStmt) {
	if w.targets[w.info.Defs[n.Label]] {
		w.entered[n.Stmt] = n.Label

		return
	}

	start, ok := w.labels[n]
	if !ok {
		start = n.Pos()
	}

	w.labels[n.Stmt] = start
}

func (w *rewriter) forLoop(n *ast.ForStmt) {
	if n.Cond != nil {
		if value := w.constant(n.Cond); value == nil {
			w.operand(n.Cond)
			w.loopSkipped(n, n.For, n.Body)
		} else if !constant.BoolVal(value) {
			return
		}
	}

	// The counts of a single condition say whether the body ran.
	if n.Cond == nil || w.constant(n.Cond) != nil || !isSingle(n.Cond) {
		w.block(n.For, "loop-entered", n.Body.Lbrace, n.Body.Rbrace)
	}
}

func (w *rewriter) rangeLoop(n *ast.RangeStmt) {
	if w.isUnevaluatedRange(n) {
		w.skipped[n.X] = true
	}

	empty, known := w.isEmpty(n.X)
	if known && empty {
		return
	}

	w.block(n.For, "loop-entered", n.Body.Lbrace, n.Body.Rbrace)

	if !known {
		w.loopSkipped(n, n.For, n.Body)
	}
}

// isEmpty reports whether e, what a range is over, has nothing in it, when that
// is known as it is built.
func (w *rewriter) isEmpty(e ast.Expr) (empty, known bool) {
	if value := w.constant(e); value != nil {
		if value.Kind() == constant.String {
			return constant.StringVal(value) == "", true
		}

		return constant.Sign(value) <= 0, true
	}

	if array := arrayOf(w.info.TypeOf(e)); array != nil {
		return array.Len() == 0, true
	}

	// Of a type parameter, Go has all the types be over the same.
	if param, ok := types.Unalias(w.info.TypeOf(e)).(*types.TypeParam); ok {
		if terms, err := typeparams.NormalTerms(param); err == nil && len(terms) > 0 {
			if array := arrayOf(terms[0].Type()); array != nil {
				return array.Len() == 0, true
			}
		}
	}

	if literal, ok := ast.Unparen(e).(*ast.CompositeLit); ok {
		return len(literal.Elts) == 0, true
	}

	return false, false
}

// arrayOf returns the type of the array that t, or what t points to, is.
func arrayOf(t types.Type) *types.Array {
	if t == nil {
		return nil
	}

	if pointer, ok := t.Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}

	array, _ := t.Underlying().(*types.Array)

	return array
}

// isUnevaluatedRange reports whether Go only takes the length of what n is over,
// as it does for an array without a call or a receive in it, whose length is a
// constant, unless n has a variable for the elements, even a blank one.
func (w *rewriter) isUnevaluatedRange(n *ast.RangeStmt) bool {
	return n.Value == nil && arrayOf(w.info.TypeOf(n.X)) != nil && !w.hasCall(n.X)
}

// hasCall reports whether e has a call or a receive in it, as the language has
// it for the length of an array: conversions, and builtins that give a
// constant, aren't calls, and a function literal's body is no part of e.
func (w *rewriter) hasCall(e ast.Expr) bool {
	found := false

	ast.Inspect(e, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			found = found || w.constant(n) == nil && !w.info.Types[n.Fun].IsType()
		case *ast.UnaryExpr:
			found = found || n.Op == token.ARROW
		}

		return true
	})

	return found
}

// loopSkipped puts a loop that can be skipped in a block, with its labels, which
// break and continue name. A goto can't enter a block, so a label that one names
// stays outside, and the loop gets another for its breaks and continues.
func (w *rewriter) loopSkipped(n ast.Stmt, keyword token.Pos, body *ast.BlockStmt) {
	start, ok := w.labels[n]
	if !ok {
		start = keyword
	}

	skipped := w.helper("H", called)
	w.counted(keyword, "loop-skipped", "", skipped, -1)

	entered := fmt.Sprintf("_bcE%s_%d", w.id, skipped)
	before := "{ " + entered + " := 0 != 0; "

	if label := w.entered[n]; label != nil && w.relabel(body, w.info.Defs[label]) {
		before += label.Name + w.labelSuffix() + ": "
	}

	w.wrap(start, w.marker(before), n.End(), w.marker(fmt.Sprintf("; if !%s { %s } }", entered, w.call("H", skipped))))
	w.wrap(body.Lbrace+1, w.marker(entered+" = 0 == 0; "), body.Lbrace+1, "")
}

func (w *rewriter) labelSuffix() string { return "_bcL" + w.id }

// relabel has the breaks and continues in body that name label name it with
// labelSuffix, and reports whether there are any.
func (w *rewriter) relabel(body *ast.BlockStmt, label types.Object) bool {
	found := false

	ast.Inspect(body, func(node ast.Node) bool {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok != token.GOTO && n.Label != nil && w.info.Uses[n.Label] == label {
			found = true

			w.wrap(n.Label.Pos(), "", n.Label.End(), w.marker(w.labelSuffix()))
		}

		return true
	})

	return found
}

// gotoTargets returns the labels that a goto in file names.
func gotoTargets(file *ast.File, info *types.Info) map[types.Object]bool {
	targets := map[types.Object]bool{}

	ast.Inspect(file, func(node ast.Node) bool {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok == token.GOTO {
			targets[info.Uses[n.Label]] = true
		}

		return true
	})

	return targets
}

// marker is a comment that finishMarkers replaces with code.
func (w *rewriter) marker(code string) string { return "/*_bc" + w.id + ":" + code + "*/" }

func (w *rewriter) markerIf(code string) string {
	if code == "" {
		return ""
	}

	return w.marker(code)
}

var markers = regexp.MustCompile(`/\*_bc[0-9a-f]{8}:(.*?)\*/`)

func finishMarkers(source string) string { return markers.ReplaceAllString(source, "$1") }

// oneLine returns source, that of an expression, without its line breaks and
// comments, to go in a marker or the report.
func oneLine(source string) string {
	var (
		s   scanner.Scanner
		out strings.Builder
	)

	file := token.NewFileSet().AddFile("", -1, len(source))
	s.Init(file, []byte(source), nil, 0)

	end, lineEnded := 0, false

	for {
		pos, tok, literal := s.Scan()
		if tok == token.EOF {
			return out.String()
		}

		start := file.Offset(pos)

		// One the scanner adds at the end of a line.
		if tok == token.SEMICOLON && literal == "\n" {
			lineEnded = true

			continue
		}

		if lineEnded && tok != token.RBRACE && tok != token.RPAREN {
			out.WriteString(";")
		}

		lineEnded = false

		if gap := source[end:start]; strings.Trim(gap, " \t") == "" {
			out.WriteString(gap)
		} else {
			out.WriteString(" ")
		}

		if literal == "" {
			literal = tok.String()
		}

		end = start + len(literal)

		if tok == token.STRING && (strings.Contains(literal, "\n") || strings.Contains(literal, "*/")) {
			if value, err := strconv.Unquote(literal); err == nil {
				literal = strings.ReplaceAll(strconv.Quote(value), "*/", `*\x2f`)
			}
		}

		out.WriteString(literal)
	}
}

func (w *rewriter) probe() int {
	return w.helper("P", fmt.Sprintf("interface{} { return _bcNever%s{} }", w.id))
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
			w.insertions = append(w.insertions, insertion{
				Line: p.Line, Col: p.Column, Size: len(add.text), offset: p.Offset, text: add.text, rank: add.rank,
			})
		}
	}
}

func (w *rewriter) position(pos token.Pos) position {
	p := w.fset.PositionFor(pos, false)

	return position{p.Line, p.Column}
}

func (w *rewriter) line(pos token.Pos) int { return w.position(pos).Line }

func (w *rewriter) text(e ast.Expr) string {
	return string(w.source[w.fset.PositionFor(e.Pos(), false).Offset:w.fset.PositionFor(e.End(), false).Offset])
}

func hasDefault(body *ast.BlockStmt) bool {
	return slices.ContainsFunc(body.List, func(stmt ast.Stmt) bool {
		clause, ok := stmt.(*ast.CaseClause)

		return ok && clause.List == nil
	})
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
