package fixture

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFixture(t *testing.T) {
	ifNoElse(true)
	ifNoElse(false)
	ifNoElse(false)

	for _, n := range []int{1, 1, 3, 4, 5} {
		ifElse(n)
	}

	empty(true)

	conditions(false, 1)
	conditions(true, 3)
	conditions(true, 2)

	literalInInit(true, true)
	literalInInit(true, false)
	literalInInit(false, true)

	named(true, false)
	named(false, true)
	nested([]bool{true, false})

	switches(1, "")
	switches(1, nil)
	switches(2, nil)
	switches(4, nil)

	ch := make(chan int, 1)
	ch <- 1
	selects(ch)
	<-ch
	selects(ch)

	bools := make(chan bool, 1)
	bools <- true
	received(bools, true)

	fallenInto(true, false)
	fallenIntoNil(func() {})
	nilTwice(func() {})
	jumpedTo(1)
	jumpedIntoLoop(3)

	for _, v := range []any{1, errFixture, nil, "s", struct {
		a int `x:"*/"`
		b int
	}{}} {
		types(v)
	}

	afterPanic(1, nil)
	predeclaredShadowed(0)
	notShadowed(struct{ x int }{})
	anyShadowed(1, 1)

	if shadowed("s") != "s" || shadowed(1) != "int" || shadowed(&runtime.Func{}) != "" {
		t.Error("shadowed")
	}

	constants(true)
	arrays([2]int{}, &[2]int{}, [0]int{}, []int(nil), true)
	sizeOf(new(int), nil)
	evaluated([]bool{true}, true, true)
	evaluated([]bool{true}, true, false)
	sameLabels(1)
	sameLabels("")

	values(nil, nil, true, true)
	values(nil, nil, true, false)
	values(errFixture, nil, false, true)
	values(errors.New("other"), func() {}, false, true)
	generic(1, 1, 2)
	generic("a", "b", "c")

	leaves(nil)
	leaves([][]int{{}, {1}, {2}})
	leaves([][]int{{3}})
	leaves([][]int{})
	anyCase(true)
	anyCase(false)
	anyCase("true")

	loops(3)
	unevaluated(nil)
	loops(0)

	taglessDefault(true)
	taglessDefault(false)
	emptySwitches(1)
	compoundLoop(true, 2)
	compoundLoop(false, 2)
	jumpedIntoBody(2)
	jumpedIntoBody(0)
	literalArrays(true, false)

	answers := make(chan bool, 2)
	answers <- true
	answers <- false
	receives(answers)
	receives(answers)

	_ = debug
	_ = blocksForever
	generated(true, true)

	// A panic or runtime.Caller names the original file and line.
	file, line := caller(true)

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile("fixture.go")
	if err != nil {
		t.Fatal(err)
	}

	// One line below the if.
	want := 2 + strings.Count(strings.Split(string(data), "\tif a && !(!a)")[0], "\n")
	if file != filepath.Join(wd, "fixture.go") || line != want {
		t.Errorf("the caller is %s:%d, want fixture.go:%d", file, line, want)
	}
}
