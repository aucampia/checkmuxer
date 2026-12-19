package gorules_test

import (
	"path/filepath"
	"testing"

	"github.com/quasilyte/go-ruleguard/analyzer"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestRules runs rules.go, as golangci-lint's gocritic does, on the cases
// in testdata, which say what each rule flags and what it lets be.
func TestRules(t *testing.T) {
	if err := analyzer.Analyzer.Flags.Set("rules", "rules.go"); err != nil {
		t.Fatal(err)
	}

	// analysistest loads the cases in module mode from the module's root,
	// so they can import checkmuxer's own packages.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	analysistest.Run(t, root, analyzer.Analyzer, "./tools/ruleguard/testdata/cases")
}
