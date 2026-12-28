package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
)

// condition is one that rewrite wraps, at its place in the original source.
type condition struct {
	line int
	text string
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
	source []byte
	// conditions are those wrapped. Condition i is counted by the helpers on
	// lines lines+1+2i, when true, and lines+2+2i, when false.
	conditions []condition
	lines      int
	insertions map[int][]insertion
}

// rewrite wraps each condition of the file named name in calls of two helpers
// of its own, one counting it true and one false:
//
//	((cond) && _bcT() == 0 || _bcF() != 0)
//
// The comparisons are untyped booleans, so the result keeps cond's type, and
// no type checking is needed. A tagless switch's case can be of another type
// that compares with true, such as any, so it is compared, as the switch does:
//
//	((cond) == true && _bcT() == 0 || _bcF() != 0)
//
// Lines stay where they are.
func rewrite(name string, source []byte) (*rewritten, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, name, source, parser.ParseComments)
	if err != nil {
		return nil, err
	}

	if !bytes.HasSuffix(source, []byte("\n")) {
		source = append(slices.Clip(source), '\n')
	}

	result := &rewritten{
		source:     source,
		lines:      bytes.Count(source, []byte("\n")),
		insertions: map[int][]insertion{},
	}

	if ast.IsGenerated(file) {
		return result, nil
	}

	operands, cases := findConditions(file)
	if len(operands) == 0 {
		return result, nil
	}

	// Helpers of one package's files mustn't share names.
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(name)))[:8]

	var (
		insertions []insertion
		helpers    strings.Builder
	)

	add := func(pos token.Pos, rank int, text string) {
		p := fset.PositionFor(pos, false)
		insertions = append(insertions, insertion{p.Offset, p.Line, p.Column, text, rank})
	}

	for i, operand := range operands {
		start, end := fset.PositionFor(operand.Pos(), false), fset.PositionFor(operand.End(), false)
		result.conditions = append(result.conditions, condition{start.Line, string(source[start.Offset:end.Offset])})

		// An outer condition opens before, and closes after, an inner one.
		add(operand.Pos(), i, "((")
		compare := ""
		if cases[operand] {
			compare = " == true"
		}

		add(operand.End(), -i, fmt.Sprintf(")%s && _bcT%s_%d() == 0 || _bcF%s_%d() != 0)", compare, id, i, id, i))

		for _, outcome := range []string{"T", "F"} {
			fmt.Fprintf(&helpers, "func _bc%s%s_%d() (z int) { return }\n", outcome, id, i)
		}
	}

	slices.SortStableFunc(insertions, func(a, b insertion) int {
		return cmp.Or(cmp.Compare(a.offset, b.offset), cmp.Compare(a.rank, b.rank))
	})

	var (
		buf  bytes.Buffer
		last int
	)

	for _, ins := range insertions {
		buf.Write(source[last:ins.offset])
		buf.WriteString(ins.text)
		last = ins.offset
		result.insertions[ins.line] = append(result.insertions[ins.line], ins)
	}

	buf.Write(source[last:])
	buf.WriteString(helpers.String())
	result.source = buf.Bytes()

	return result, nil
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

// findConditions returns the conditions to wrap, outer before inner, and which
// of them are a tagless switch's cases.
func findConditions(file *ast.File) ([]ast.Expr, map[ast.Expr]bool) {
	var found []ast.Expr

	cases := map[ast.Expr]bool{}

	add := func(exprs ...ast.Expr) {
		for _, e := range exprs {
			if e != nil && !isCompound(e) {
				found = append(found, e)
			}
		}
	}

	unevaluated := map[ast.Node]bool{}

	ast.Inspect(file, func(node ast.Node) bool {
		if unevaluated[node] {
			return true
		}

		switch n := node.(type) {
		case *ast.CallExpr:
			if f, ok := n.Fun.(*ast.Ident); ok && (f.Name == "len" || f.Name == "cap") {
				for _, arg := range n.Args {
					markOperators(arg, unevaluated)
				}
			}
		case *ast.RangeStmt:
			markOperators(n.X, unevaluated)
		case *ast.GenDecl:
			// A call isn't allowed in a constant.
			return n.Tok != token.CONST
		case *ast.ArrayType:
			return false
		case *ast.BinaryExpr:
			if n.Op == token.LAND || n.Op == token.LOR {
				add(n.X, n.Y)
			}
		case *ast.UnaryExpr:
			if n.Op == token.NOT {
				add(n.X)
			}
		case *ast.IfStmt:
			add(n.Cond)
		case *ast.ForStmt:
			add(n.Cond)
		case *ast.SwitchStmt:
			if n.Tag != nil {
				break
			}

			for _, stmt := range n.Body.List {
				// A case of several is left to its clause's count.
				if clause, ok := stmt.(*ast.CaseClause); ok && len(clause.List) == 1 {
					add(clause.List[0])

					cases[clause.List[0]] = true
				}
			}
		}

		return true
	})

	// Inspect meets a condition's parent first, so sorting by where each
	// starts, the longer first, puts outer before inner.
	slices.SortStableFunc(found, func(a, b ast.Expr) int {
		return cmp.Or(cmp.Compare(a.Pos(), b.Pos()), cmp.Compare(b.End(), a.End()))
	})

	return found, cases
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
