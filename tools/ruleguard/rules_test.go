package gorules_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/quasilyte/go-ruleguard/analyzer"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestRules runs rules.go, as golangci-lint's gocritic does, on the cases
// in ./cases, which say what each rule flags and what it lets be.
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

	t.Setenv("GOFLAGS", strings.TrimSpace(os.Getenv("GOFLAGS")+" -tags=rulecases"))
	results := analysistest.Run(t, root, analyzer.Analyzer, "./tools/ruleguard/cases")

	// A file the build leaves out has no want comments to miss, so it would
	// pass untested.
	var built []string

	for _, result := range results {
		for _, file := range result.Pass.Files {
			built = append(built, filepath.Base(result.Pass.Fset.Position(file.Pos()).Filename))
		}
	}

	files, err := filepath.Glob(filepath.Join("cases", "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	for _, file := range files {
		if !slices.Contains(built, filepath.Base(file)) {
			t.Errorf("%s isn't built, so its cases aren't checked", file)
		}
	}
}

// TestRulesNameNoMajorVersion keeps import paths naming a major version out of
// rules.go's strings, which Renovate doesn't rewrite on a major update.
func TestRulesNameNoMajorVersion(t *testing.T) {
	src, err := os.ReadFile("rules.go")
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range regexp.MustCompile("[\"`][*\\[\\]]*[\\w-]+(\\.[\\w-]+)+(/[\\w.-]+)*/v\\d+([./][\\w./-]*)?[\"`]").FindAll(src, -1) {
		t.Errorf("rules.go names %s: match any major version, as isGitHubClient does", path)
	}
}
