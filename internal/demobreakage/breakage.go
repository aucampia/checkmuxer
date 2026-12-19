// Package demobreakage breaks the Go checks on purpose, for the failing demo
// PR. Nothing imports it.
package demobreakage

import (
	"fmt"
	"os"

	"golang.org/x/text/language"
)

// Greet prints a language tag, assigns a variable to itself, and ignores the
// error from removing a file.
func Greet(tag string) {
	tag = tag
	t, _ := language.Parse(tag)
	fmt.Println(t.String())
	os.Remove("demo-breakage.tmp")
}

// Unused is called by nothing.
func Unused() int {
		return 1
}
