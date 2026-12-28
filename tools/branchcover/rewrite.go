package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/scanner"
	"go/token"
	"hash/crc32"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// helperBranch is a branch counted by helper functions that rewrite adds.
type helperBranch struct {
	line int
	kind string
	// detail is the source of the condition, value or type, if it is of one.
	detail string
	// The branch's count is that of helper less that of minus, or helper's
	// alone when minus is negative. Nothing counts it when helper is negative.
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
	// stamp is the columns where the block of the last helper, which nothing
	// calls, starts and ends. It depends on the source, so it tells whether a profile was
	// made from this one: a profile has only positions and counts.
	stamp      [2]int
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
func rewrite(path string, source []byte) (*rewritten, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, path, source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	if at := lineDirective(fset, file); at != "" {
		return nil, fmt.Errorf("%s: a line directive has cover name another file, which can't be measured", at)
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
		targets:     gotoTargets(file),
		entered:     map[ast.Stmt]string{},
		unsafe:      unsafeNames(file),
	}

	if !ast.IsGenerated(file) {
		ast.Inspect(file, w.visit)

		hash := crc32.ChecksumIEEE(source)
		w.helper("S", fmt.Sprintf("struct{} {%*sreturn struct{}{}%*s}", 1+hash%4096, "", 1+hash>>12%4096, ""))
	}

	return w.result(), nil
}

var directive = regexp.MustCompile(`^/[/*]line .*:\d+(\*/)?$`)

// lineDirective returns where file's first line directive is, if it has one.
func lineDirective(fset *token.FileSet, file *ast.File) string {
	for _, group := range file.Comments {
		for _, comment := range group.List {
			at := fset.PositionFor(comment.Pos(), false)
			if directive.MatchString(comment.Text) && (at.Column == 1 || comment.Text[1] == '*') {
				return at.String()
			}
		}
	}

	return ""
}

// called is the result type and body of a helper that is only counted. The code
// added names nothing predeclared, as the source can shadow that.
const called = "struct{} { return struct{}{} }"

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
	// labels are where the labels of labelled statements start, but for those up
	// to the last that a goto names.
	labels map[ast.Stmt]token.Pos
	// targets are the labelled statements that a goto names.
	targets map[ast.Stmt]bool
	// entered has the label of each statement whose own label a goto names.
	entered map[ast.Stmt]string
	// unsafe are the names unsafe is imported under.
	unsafe []string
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
		last := w.helpers[len(w.helpers)-1]
		r.stamp = [2]int{strings.Index(last, "return") + 1, strings.LastIndex(last, "}") + 2}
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
		w.unmeasured(node)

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
		if w.isSizeof(n) {
			ast.Inspect(n, func(node ast.Node) bool {
				w.unmeasured(node)

				return true
			})

			return false
		}

		for _, arg := range n.Args {
			if isLen(n) && !isEvaluated(arg) {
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
		if w.targets[n] {
			w.entered[n.Stmt] = n.Label.Name

			break
		}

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
		// Go also evaluates an array for its elements.
		if element, ok := n.Value.(*ast.Ident); !isEvaluated(n.X) && (n.Value == nil || ok && element.Name == "_") {
			markOperators(n.X, w.unevaluated)
		}

		if !neverEmpty(n.X) {
			w.loop(n, n.For, n.Body)
		}
	case *ast.SwitchStmt:
		if n.Tag == nil {
			w.taglessCases(n)
		} else {
			w.tagCases(n)
		}

		// The last value of one without a tag says whether none matched.
		if n.Tag != nil || len(n.Body.List) == 0 {
			w.noMatch(n.Switch, n.Body)
		}
	case *ast.TypeSwitchStmt:
		w.typeCases(n)
		w.noMatch(n.Switch, n.Body)
	}

	return true
}

// unmeasured records the conditions of an operator markOperators marked.
func (w *rewriter) unmeasured(node ast.Node) {
	var operands []ast.Expr

	switch n := node.(type) {
	case *ast.BinaryExpr:
		if isCompound(n) {
			operands = []ast.Expr{n.X, n.Y}
		}
	case *ast.UnaryExpr:
		if isCompound(n) {
			operands = []ast.Expr{n.X}
		}
	}

	for _, e := range operands {
		if !isCompound(e) {
			w.branches = append(w.branches, helperBranch{w.line(e.Pos()), "cond", w.text(e), -1, -1})
		}
	}
}

// operand wraps e, unless its own operands are wrapped.
func (w *rewriter) operand(e ast.Expr) {
	if !isCompound(e) {
		w.condition(e, e.Pos(), "cond", w.text(e), "")
	}
}

// condition wraps e to count kind-true and kind-false, at the line of at.
func (w *rewriter) condition(e ast.Expr, at token.Pos, kind, detail, compare string) {
	whenTrue, whenFalse := w.helper("H", called), w.helper("H", called)
	line := w.line(at)

	w.branches = append(w.branches,
		helperBranch{line, kind + "-true", detail, whenTrue, -1},
		helperBranch{line, kind + "-false", detail, whenFalse, -1})
	w.wrap(e.Pos(), "((", e.End(), fmt.Sprintf(")%s && %s == (struct{}{}) || %s != (struct{}{}))", compare, w.call("H", whenTrue), w.call("H", whenFalse)))
}

func (w *rewriter) taglessCases(n *ast.SwitchStmt) {
	for _, value := range caseValues(n) {
		// One negated is counted by what it negates.
		if !isCompound(value) || !isSingle(value) {
			w.condition(value, value.Pos(), "cond", w.text(value), " == (0 == 0)")
		}
	}
}

func (w *rewriter) tagCases(n *ast.SwitchStmt) {
	fallsOn := false

	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}

		fallenInto := fallsOn
		fallsOn = fallsThrough(clause.Body)

		// The count of a clause of one value is the value's, unless it is fallen into.
		if values := clause.List; !onlyNil(n) && (len(values) > 1 || len(values) == 1 && fallenInto) {
			before := w.probe()
			w.wrap(values[0].Pos(), w.call("P", before)+", ", values[0].Pos(), "")

			for _, value := range values {
				after := w.probe()
				w.branches = append(w.branches, helperBranch{w.line(value.Pos()), "case-value", w.text(value), before, after})
				w.wrap(value.Pos(), "", value.End(), ", "+w.call("P", after))
				before = after
			}
		}
	}
}

// typeCases has each clause of several types find which it was. What the switch
// binds is in such a clause still the interface.
func (w *rewriter) typeCases(n *ast.TypeSwitchStmt) {
	bound := boundName(n)

	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok || len(clause.List) < 2 {
			continue
		}

		if namesBound(n, clause) {
			for _, t := range clause.List {
				w.branches = append(w.branches, helperBranch{w.line(t.Pos()), "case-type", w.text(t), -1, -1})
			}

			continue
		}

		if bound == "" {
			bound = "_bcV" + w.id
			w.wrap(n.Assign.Pos(), w.marker(bound+" := "), n.Assign.Pos(), "")
		}

		var cases strings.Builder

		for _, t := range clause.List {
			matched := w.helper("H", called)
			w.branches = append(w.branches, helperBranch{w.line(t.Pos()), "case-type", w.text(t), matched, -1})
			fmt.Fprintf(&cases, "case %s: %s; ", oneLine(w.text(t)), w.call("H", matched))
		}

		w.wrap(clause.Colon+1, w.marker(fmt.Sprintf("switch interface{}(%s).(type) { %s}; ", bound, &cases)), clause.Colon+1, "")
	}
}

// boundName returns the name of the variable a type switch binds, if any.
func boundName(n *ast.TypeSwitchStmt) string {
	if assign, ok := n.Assign.(*ast.AssignStmt); ok {
		if name, ok := assign.Lhs[0].(*ast.Ident); ok {
			return name.Name
		}
	}

	return ""
}

// namesBound reports whether a type of clause has the name of the variable n
// binds. The clause's body has the variable, not the type or package.
func namesBound(n *ast.TypeSwitchStmt, clause *ast.CaseClause) bool {
	bound, found := boundName(n), false

	var visit func(ast.Node) bool

	visit = func(node ast.Node) bool {
		switch x := node.(type) {
		case *ast.Ident:
			found = found || x.Name == bound
		case *ast.SelectorExpr:
			// What it selects isn't looked up by its name alone.
			ast.Inspect(x.X, visit)

			return false
		case *ast.Field:
			// Nor is the name of a field, a method or a parameter.
			ast.Inspect(x.Type, visit)

			return false
		}

		return true
	}

	for _, t := range clause.List {
		ast.Inspect(t, visit)
	}

	return found
}

// noMatch adds a default to a switch that has none.
func (w *rewriter) noMatch(keyword token.Pos, body *ast.BlockStmt) {
	if hasDefault(body) {
		return
	}

	none := w.helper("H", called)
	w.branches = append(w.branches, helperBranch{w.line(keyword), "implicit-default", "", none, -1})

	code := "default: " + w.call("H", none) + " "
	if len(body.List) > 0 {
		// Ends a last statement on the same line.
		code = "; " + code
	}

	w.wrap(body.Rbrace, w.marker(code), body.Rbrace, "")
}

// loop puts a loop that can be skipped in a block, with its labels, which break
// and continue name. A goto can't enter a block, so a label that one names stays
// outside, and the loop gets another for its breaks and continues.
func (w *rewriter) loop(n ast.Stmt, keyword token.Pos, body *ast.BlockStmt) {
	start, ok := w.labels[n]
	if !ok {
		start = keyword
	}

	skipped := w.helper("H", called)
	w.branches = append(w.branches, helperBranch{w.line(keyword), "loop-skipped", "", skipped, -1})

	entered := fmt.Sprintf("_bcE%s_%d", w.id, skipped)
	before := "{ " + entered + " := 0 != 0; "

	if label := w.entered[n]; label != "" && w.relabel(body, label) {
		before += label + w.labelSuffix() + ": "
	}

	w.wrap(start, w.marker(before), n.End(), w.marker(fmt.Sprintf("; if !%s { %s } }", entered, w.call("H", skipped))))
	w.wrap(body.Lbrace+1, w.marker(entered+" = 0 == 0; "), body.Lbrace+1, "")
}

// neverEmpty reports whether e, what a range is over, is a literal that has
// something in it, so that the loop can't be skipped.
func neverEmpty(e ast.Expr) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.CompositeLit:
		if array, ok := x.Type.(*ast.ArrayType); ok && len(x.Elts) == 0 {
			return array.Len != nil && neverEmpty(array.Len)
		}

		return len(x.Elts) > 0
	case *ast.BasicLit:
		value := constant.MakeFromLiteral(x.Value, x.Kind, 0)
		if x.Kind == token.STRING {
			return constant.StringVal(value) != ""
		}

		return constant.Sign(value) != 0
	}

	return false
}

func (w *rewriter) labelSuffix() string { return "_bcL" + w.id }

// relabel has the breaks and continues in body that name label name it with
// labelSuffix, and reports whether there are any.
func (w *rewriter) relabel(body *ast.BlockStmt, label string) bool {
	found := false

	inspectFunction(body, func(node ast.Node) {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok != token.GOTO && n.Label != nil && n.Label.Name == label {
			found = true

			w.wrap(n.Label.Pos(), "", n.Label.End(), w.marker(w.labelSuffix()))
		}
	})

	return found
}

// marker is a comment that finishMarkers replaces with code.
func (w *rewriter) marker(code string) string { return "/*_bc" + w.id + ":" + code + "*/" }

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

// onlyNil reports whether a tagged switch has no value but nil. What it compares
// can then be of a type that compares with nothing else, such as a func, so it
// can't have a probe.
func onlyNil(n *ast.SwitchStmt) bool {
	return !slices.ContainsFunc(caseValues(n), func(value ast.Expr) bool {
		name, ok := ast.Unparen(value).(*ast.Ident)

		return !ok || name.Name != "nil"
	})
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

// gotoTargets returns the labelled statements that a goto in file names.
func gotoTargets(file *ast.File) map[ast.Stmt]bool {
	targets := map[ast.Stmt]bool{}

	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncDecl:
			if n.Body != nil {
				markTargets(n.Body, targets)
			}
		case *ast.FuncLit:
			markTargets(n.Body, targets)
		}

		return true
	})

	return targets
}

func markTargets(body *ast.BlockStmt, targets map[ast.Stmt]bool) {
	gotos := map[string]bool{}

	inspectFunction(body, func(node ast.Node) {
		if n, ok := node.(*ast.BranchStmt); ok && n.Tok == token.GOTO {
			gotos[n.Label.Name] = true
		}
	})
	inspectFunction(body, func(node ast.Node) {
		if n, ok := node.(*ast.LabeledStmt); ok && gotos[n.Label.Name] {
			targets[n] = true
		}
	})
}

// inspectFunction visits what is in body but not in a function literal in it,
// whose labels are its own.
func inspectFunction(body *ast.BlockStmt, visit func(ast.Node)) {
	ast.Inspect(body, func(node ast.Node) bool {
		if _, ok := node.(*ast.FuncLit); ok {
			return false
		}

		visit(node)

		return true
	})
}

func isLen(n *ast.CallExpr) bool {
	f, ok := ast.Unparen(n.Fun).(*ast.Ident)

	return ok && (f.Name == "len" || f.Name == "cap")
}

// isSizeof reports whether n is a call of what is in unsafe that never evaluates
// its argument.
func (w *rewriter) isSizeof(n *ast.CallExpr) bool {
	name, pkg := "", "."

	switch f := ast.Unparen(n.Fun).(type) {
	case *ast.Ident:
		name = f.Name
	case *ast.SelectorExpr:
		if x, ok := f.X.(*ast.Ident); ok {
			name, pkg = f.Sel.Name, x.Name
		}
	}

	return slices.Contains(w.unsafe, pkg) && slices.Contains([]string{"Sizeof", "Alignof", "Offsetof"}, name)
}

// unsafeNames returns the names file imports unsafe under.
func unsafeNames(file *ast.File) []string {
	var names []string

	for _, spec := range file.Imports {
		if spec.Path.Value != `"unsafe"` && spec.Path.Value != "`unsafe`" {
			continue
		}

		if spec.Name != nil {
			names = append(names, spec.Name.Name)
		} else {
			names = append(names, "unsafe")
		}
	}

	return names
}

// isEvaluated reports whether the source alone shows that Go evaluates e, the
// argument of a len or cap or what a range is over. It doesn't evaluate an
// array there, and takes its length as a constant, unless e has a call or a
// receive in it.
func isEvaluated(e ast.Expr) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.SliceExpr:
		return true
	case *ast.CompositeLit:
		array, ok := x.Type.(*ast.ArrayType)
		_, isMap := x.Type.(*ast.MapType)

		if isMap || ok && array.Len == nil {
			return true
		}
	}

	evaluated := false

	ast.Inspect(e, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			evaluated = evaluated || isCall(n)
		case *ast.UnaryExpr:
			evaluated = evaluated || n.Op == token.ARROW
		}

		return true
	})

	return evaluated
}

// isCall reports whether n can only be a call. With one argument, it can be a
// conversion, and these builtins can be constants.
func isCall(n *ast.CallExpr) bool {
	if _, ok := ast.Unparen(n.Fun).(*ast.FuncLit); ok {
		return true
	}

	f, ok := ast.Unparen(n.Fun).(*ast.Ident)
	if ok && slices.Contains([]string{"min", "max", "complex"}, f.Name) {
		return false
	}

	return len(n.Args) != 1 || n.Ellipsis.IsValid()
}

// markOperators marks the boolean operators of e, which Go might not evaluate: wrapping them adds calls, which could have Go evaluate
// it. The bodies of function literals are no part of that.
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
