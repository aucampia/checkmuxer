// Package fixture has a branch of every kind. A want comment lists the
// branches that start on its line, with the counts the test's calls give.
package fixture

import "runtime"

type flag bool

// A constant can't be wrapped.
const debug = true && !false

func ifNoElse(a bool) int {
	n := 0
	if a { // want: cond-true=1 cond-false=2
		n++
	}

	return n
}

func ifElse(n int) int {
	if n == 1 { // want: cond-true=2 cond-false=3
		return 1
	} else if n == 2 { // want: cond-true=0 cond-false=3
		return 2
	} else {
		return 3
	}
}

func empty(a bool) {
	if a { // want: cond-true=1 cond-false=0
	}
}

func conditions(a flag, b int) bool {
	if a && b > 2 { // want: if-true=1 if-false=2 cond-true=2 cond-false=1 cond-true=1 cond-false=1
		return true
	}

	return !(b == 0 || // want: cond-true=0 cond-false=2
		b == 1) // want: cond-true=1 cond-false=1
}

func literalInInit(a, b bool) {
	if n := count(func() bool { return a }); n > 0 && b { // want: if-true=1 if-false=2 cond-true=2 cond-false=1 cond-true=1 cond-false=1
		return
	}

	if !a { // want: cond-true=1 cond-false=1
		return
	}
}

func count(f func() bool) int {
	if f() { // want: cond-true=2 cond-false=1
		return 1
	}

	return 0
}

func named(a, b flag) flag { return a && !b } // want: cond-true=1 cond-false=1 cond-true=0 cond-false=1

func nested(xs []bool) bool {
	return second(xs, true && xs[0]) && !xs[1] // want: cond-true=1 cond-false=0 cond-true=1 cond-false=0 cond-true=1 cond-false=0 cond-true=0 cond-false=1
}

func second(_ []bool, v bool) bool { return v }

func first(xs []bool, v bool) []bool {
	if v { // want: cond-true=1 cond-false=0
		return xs[:1]
	}

	return nil
}

func switches(n int, v any) {
	switch n { // want: implicit-default=1
	case 1: // want: case=2
		// Only a comment.
	case 2, 3: // want: case=1

		// A comment first.
		n++
	}

	switch {
	case n == 1: // want: cond-true=2 cond-false=2
	}

	switch { // want: implicit-default=1
	case n == 1: // want: cond-true=2 cond-false=2
	case n == 2, n == 3: // want: case=1
	}

	switch n {
	case 1: // want: case=2
	default: // want: case=2
	}

	switch n {
	case 1: // want: case=2
		fallthrough
	case 9: // want: case=2
		n++
	}

	switch n {
	case 2: // want: case=2
		goto next
	next:
		fallthrough
	case 9: // want: case=2
		n++
	}

	switch v.(type) { // want: implicit-default=3
	case string: // want: case=1
	}
}

func fallenInto(a, b bool) {
	switch {
	case a: // want: cond-true=1 cond-false=0
		fallthrough
	case b: // want: case=1 cond-true=0 cond-false=0
	}
}

func jumpedTo(n int) {
again:
	switch n { // unmeasured: implicit-default
	case 1: // want: case=1
		n++
		goto again
	}
}

func anyCase(v any) {
	switch {
	case v: // want: cond-true=1 cond-false=2
	}
}

func selects(ch chan int) {
	select {
	case <-ch: // want: case=1
	default: // want: case=1
	}

	select {
	case ch <- 1: // want: case=2
	}
}

func loops(n int) {
	for range n { // want: loop-entered=3
		func() {}()
	}

	for i := 0; i < 0; i++ { // want: cond-true=0 cond-false=2
		n++
	}
}

// unevaluated has arrays Go takes only the length of.
func unevaluated(p *bool) int {
	n := 0

	for range [1]bool{*p && true} { // want: loop-entered=1
		n++
	}

	for range first([]bool{true}, func() bool { return p == nil && n > 0 }()) { // want: loop-entered=1 cond-true=1 cond-false=0 cond-true=1 cond-false=0
		n++
	}

	return [...]int{len([1]bool{true && false}): n}[1]
}

func never(a bool) {
	if a { // want: cond-true=0 cond-false=0
		return
	}

	switch {
	case !a: // want: cond-true=0 cond-false=0
	}
}

func caller(a bool) (string, int) {
	if a && !(!a) { // want: if-true=1 if-false=0 cond-true=1 cond-false=0 cond-true=1 cond-false=0
		_, file, line, _ := runtime.Caller(0)
		return file, line
	}

	return "", 0
}
