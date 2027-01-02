// Package demobreakage breaks the Go checks on purpose, for the failing demo
// PR. Nothing imports it.
package demobreakage

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

// Greet prints a YAML value, assigns a variable to itself, and ignores the
// error from removing a file.
func Greet(text string) {
	text = text
	var value any
	_ = yaml.Unmarshal([]byte(text), &value)
	fmt.Println(value)
	os.Remove("demo-breakage.tmp")
}

// Unused is called by nothing.
func Unused() int {
		return 1
}
