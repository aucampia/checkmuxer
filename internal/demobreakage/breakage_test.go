package demobreakage

import "testing"

func TestGreetFails(t *testing.T) {
	Greet("en")
	t.Fatal("this test always fails, for the failing demo PR")
}
