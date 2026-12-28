// Package fixture has a branch of every kind. A want comment lists the
// branches that start on its line, with the counts the test's calls give.
package fixture

import (
	"errors"
	"runtime"
	"unsafe"
)

var errFixture = errors.New("fixture")

type flag bool

// A constant has no branches, and can't be wrapped.
const (
	debug  = true && !false
	length = 2
)

type bools [1]bool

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
	return second(xs, true && xs[0]) && !xs[1] // want: cond-true=1 cond-false=0 cond-true=1 cond-false=0 cond-true=0 cond-false=1
}

func second(_ []bool, v bool) bool { return v }

func received(ch chan bool, b bool) {
	for range [1]bool{<-ch && b} { // want: loop-entered=1 cond-true=1 cond-false=0 cond-true=1 cond-false=0
	}
}

func negated(b bool) [1]bool { return [1]bool{!b} } // want: cond-true=1 cond-false=1

func either(xs []bool, _ bool) []bool { return xs }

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
	case 2, 3: // want: case-value=1 case-value=0

		// A comment first.
		n++
	}

	switch {
	case n == 1: // want: cond-true=2 cond-false=2
	}

	switch {
	case n == 1: // want: cond-true=2 cond-false=2
	case n == 2, n == 3: // want: cond-true=0 cond-false=2 cond-true=1 cond-false=1
	}

	switch n {
	case 1: // want: case=2
	default: // want: case=2
	}

	switch n { // want: implicit-default=2
	case 1: // want: case=2
		fallthrough
	case 9: // want: case=2 case-value=0
		n++
	}

	switch n { // want: implicit-default=2
	case 2: // want: case=2
		goto next
	next:
		fallthrough
	case 9: // want: case=2 case-value=0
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

// fallenIntoNil's f compares with nothing but nil.
func fallenIntoNil(f func()) {
	switch f {
	default: // want: case=1
		fallthrough
	case nil: // want: case=1
	}
}

func nilTwice(f func()) {
	switch f { // want: implicit-default=1
	case nil, nil: // want: case=0
	}
}

func jumpedTo(n int) {
again:
	switch n { // want: implicit-default=1
	case 1: // want: case=1
		n++
		goto again
	}

	var v any = n
types:
	switch v.(type) { // want: implicit-default=1
	case int: // want: case=1
		v = nil
		goto types
	}
loop:
	for range n - 2 { // want: loop-entered=0 loop-skipped=2
	}

	if n == 2 { // want: cond-true=1 cond-false=1
		n++
		n -= 3
		goto loop
	}
}

func jumpedIntoLoop(n int) {
	goto loop
loop:
	for i := range n { // want: loop-entered=2 loop-skipped=1
	each:
		for range 2 { // want: loop-entered=2
			if i == 1 { // want: cond-true=1 cond-false=1
				break loop
			}

			if n < 0 { // want: cond-true=0 cond-false=1
				break each
			}

			continue loop
		}
	}

	if n > 0 { // want: cond-true=1 cond-false=1
		n = 0
		goto loop
	}

outer:
inner:
	for n < 2 { // want: cond-true=2 cond-false=0 loop-skipped=0
		n++
		if n == 1 { // want: cond-true=1 cond-false=1
			goto outer
		}

		break inner
	}
}

func types(v any) {
	switch v.(type) { // want: implicit-default=1
	case int, error: // want: case-type=1 case-type=1
	case nil, struct { // want: case-type=1 case-type=1
		a int `x:"*/"` // A comment.
		b int
	}:
	}

	switch x := v.(type) { // want: implicit-default=4
	case string, []byte: // want: case-type=1 case-type=0
		_ = x
	}
}

func afterPanic(v any, f func()) {
	defer func() { _ = recover() }()

	panics()

	switch v.(type) { // want: implicit-default=0
	case int: // want: case=0
	}

	switch f { // want: implicit-default=0
	case nil: // want: case=0
	}
}

func panics() { panic(errFixture) }

// evaluated has conditions where Go would take only the length of an array.
func evaluated(xs []bool, a, b bool) int {
	n := 0

	for _, x := range [1]bool{a && b} { // want: loop-entered=2 cond-true=2 cond-false=0 cond-true=1 cond-false=1
		if x { // want: cond-true=1 cond-false=1
			n++
		}
	}

	for i, _ := range [1]bool{a || b} { // want: loop-entered=2 cond-true=2 cond-false=0 cond-true=0 cond-false=0
		n += i
	}

	for range either(xs, !b) { // want: loop-entered=2 loop-skipped=0 cond-true=1 cond-false=1
		n++
	}

	for range negated(!b) { // want: loop-entered=2 cond-true=1 cond-false=1
		n++
	}

	return n + len([]bool{!a}) + len(([]bool{!b})[:]) // want: cond-true=2 cond-false=0 cond-true=1 cond-false=1
}

// sameLabels has jumpedTo's labels, without its gotos.
func sameLabels(v any) {
types:
	switch v.(type) { // want: implicit-default=1
	case int: // want: case=1
		break types
	}

	func() {
	loop:
		for range 2 { // want: loop-entered=2
			break loop
		}
	}()
}

func anyCase(v any) {
	switch {
	case v: // want: cond-true=1 cond-false=2
	}
}

func values(err error, f func(), a, b bool) {
	switch err { // want: implicit-default=1
	case nil, errFixture: // want: case-value=2 case-value=1
	}

	switch f { // want: implicit-default=1
	case nil: // want: case=3
	}

	switch {
	case a && b, a: // want: cond-true=1 cond-false=3 cond-true=1 cond-false=2 cond-true=2 cond-false=2 cond-true=1 cond-false=1
	case !b: // want: cond-true=2 cond-false=0
	}

	switch a && b { // want: cond-true=2 cond-false=2 cond-true=1 cond-false=1
	case true: // want: case=1
	default: // want: case=3
	}
}

func generic[T comparable](x, y, z T) int {
	switch x { // want: implicit-default=1
	case y, // want: case-value=1
		z: // want: case-value=0
		return 1
	}

	return 0
}

func leaves(xss [][]int) int {
outer:
	for i, xs := range xss { // want: loop-entered=4 loop-skipped=2
		for _, x := range xs { // want: loop-entered=3 loop-skipped=1
			switch x { // want: implicit-default=0
			case 1: // want: case=1
				continue outer
			case 2: // want: case=1
				break outer
			case 3: // want: case=1
				return i
			}
		}
	}

	for { // want: loop-entered=3
		break
	}

	for i := range seq { // want: loop-entered=3 loop-skipped=0
		return i
	}

	return 0
}

func seq(yield func(int) bool) { yield(1) }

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
	for range "ab" { // want: loop-entered=4
	}

	for range 0x0 {
	}

	for range [2]int{} { // want: loop-entered=4
	}

	for range [0]int{} {
	}

	for range 0 {
	}

	for range []int{} {
	}

	for range n { // want: loop-entered=3 loop-skipped=1
		func() {}()
	}

	for i := 0; i < 0; i++ { // want: cond-true=0 cond-false=2 loop-skipped=2
		n++
	}
}

// unevaluated has what Go doesn't evaluate, which would panic if it did, and
// which has no branches.
func unevaluated(p *bool) int {
	n := 0

	for range [1]bool{*p && true} { // want: loop-entered=1
		n++
	}

	for _ = range bools([1]bool{!*p}) { // want: loop-entered=1
		n++
	}

	for range map[bool][2]int{}[*p && true] { // want: loop-entered=2
		n++
	}

	for i := range &[1]bool{*p || true} { // want: loop-entered=1
		n += i
	}

	for range first([]bool{true}, func() bool { return p == nil && n > 0 }()) { // want: loop-entered=1 loop-skipped=0 cond-true=1 cond-false=0 cond-true=1 cond-false=0
		n++
	}

	n += (len)([1]bool{*p && true}) - 1
	n += len(bools([1]bool{*p && true}))
	n += int((unsafe.Sizeof)(*p && second(nil, *p)))
	n += int(unsafe.Sizeof(func() bool {
		if *p {
			return true
		}

		switch n {
		case 1, 2:
		case 3:
		}

		for range n {
		}

		return !*p
	}()))
	n += [...]int{len([1]bool{true && false}): n}[1]

	return [...]int{len([1]flag{flag(true && false)}): n}[1]
}

// sizeOf's size is no constant, but still not evaluated.
func sizeOf[T any](p *T, a *bool) uintptr {
	return unsafe.Sizeof(func() T {
		if *a && !*a {
			return *p
		}

		return *p
	}())
}

// arrays ranges over what is an array whatever the types are, and Go evaluates.
func arrays[A ~[2]int, P interface{ *[2]int }, E [0]int, S []int](a A, p P, e E, s S, b bool) {
	for range a { // want: loop-entered=2
	}

	for range p { // want: loop-entered=2
	}

	for range e {
	}

	for range s { // want: loop-entered=0 loop-skipped=1
	}

	for range map[bool]A{true: a}[b && true] { // want: loop-entered=2 cond-true=1 cond-false=0
	}
}

func constants(x bool) {
	if debug {
	}

	if !debug || length > 3 {
		panics()
	}

	if debug && x { // want: if-true=1 if-false=0 cond-true=1 cond-false=0
	}

	switch {
	case debug: // want: case=1
	}

	switch {
	case !debug:
		fallthrough
	case false, length > 3:
		panics()
	case !debug, !x: // want: cond-true=1 cond-false=0
		fallthrough
	case !debug: // want: case=0
	case x: // want: cond-true=1 cond-false=0
	}

	for debug { // want: loop-entered=1
		break
	}

	for !debug {
	}

	for range length { // want: loop-entered=2
	}

	for range length - 2 {
	}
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

// Nothing can call it, so cover leaves it out.
func _(a bool) {
	if a {
		println()
	}

	for range 3 {
	}
}

// shadowed has variables of the names of what their clauses' types name.
func shadowed(v any) string {
	switch flag := v.(type) { // want: implicit-default=1
	case int: // want: case=1
	case flag, string: // want: case-type=0 case-type=1
		_ = flag
	}

	switch runtime := v.(type) { // want: implicit-default=0
	case runtime.Error, *runtime.Func: // want: case-type=0 case-type=1
		return ""
	case int: // want: case=1
		v = runtime + 1
	case string: // want: case=1
		return runtime
	}

	return "int"
}

func anyShadowed(v interface{}, any int) int {
	switch v.(type) { // want: implicit-default=0
	case int, string: // want: case-type=1 case-type=0
		return any
	}

	return 0
}

func notShadowed(v any) {
	switch x := v.(type) { // want: implicit-default=0
	case error, interface{ x(x int) }, struct{ x int }: // want: case-type=0 case-type=0 case-type=1
		_ = x
	}
}

func predeclaredShadowed(v interface{}) {
	true, false := v == nil, v != nil

	switch {
	case false: // want: cond-true=1 cond-false=0
	}

	for range v.(int) { // want: loop-entered=0 loop-skipped=1
	}

	_ = true
}

func taglessDefault(a bool) {
	switch {
	case a: // want: cond-true=1 cond-false=1
	default: // want: case=1
	}
}

func emptySwitches(v any) {
	switch { // want: implicit-default=1
	}

	switch v { // want: implicit-default=1
	}

	switch v.(type) { // want: implicit-default=1
	}
}

// Nothing can come back from calling it.
func blocksForever() { select {} }

func compoundLoop(a bool, n int) {
	for a && n > 0 { // want: loop-entered=2 loop-skipped=1 cond-true=3 cond-false=1 cond-true=2 cond-false=1
		n--
	}
}

func jumpedIntoBody(n int) {
	i := 0
again:
	for i < n { // want: cond-true=2 cond-false=1 loop-skipped=1
		i++
		for { // want: loop-entered=2
			break
		}

		if i == 1 { // want: cond-true=1 cond-false=1
			goto next
		}

		break again
	next:
		continue
	}

	if i > n { // want: cond-true=0 cond-false=2
		goto again
	}
}

// literalArrays ranges over arrays Go only takes the length of, having no
// call in them, and one it evaluates.
func literalArrays(a, b bool) {
	for range [1]func() bool{func() bool { // want: loop-entered=1
		panics()

		return a && b
	}} {
	}

	for range [1]int{len([1]bool{a && b})} { // want: loop-entered=1
	}

	for range [2]bool{second(nil, a && b), second(nil, b)} { // want: loop-entered=2 cond-true=1 cond-false=0 cond-true=0 cond-false=1
	}
}

func receives(ch chan bool) {
	if <-ch { // want: cond-true=1 cond-false=1
		return
	}
}
