package spec_test

import (
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestNpmExample(t *testing.T) {
	t.Parallel()

	env := append([]string{"npm_config_update_notifier", "false", "npm_config_fund", "false", "npm_config_audit", "false"}, spec.NpmCache(t)...)

	runToolExample(t, toolExample{
		requires:    []string{"npm", "node"},
		example:     "npm",
		env:         func(string) []string { return env },
		setup:       []string{"npm", "ci", "--prefer-offline"},
		all:         []string{"npm", "run", "-s", "validate"},
		checks:      exampleChecks(),
		failTool:    "sphinx-build",
		failChecks:  docsChecks(),
		session:     []string{"npm", "run", "-s", "docs-eval"},
		sessionName: "docs-eval",
		sessionTool: "uv",
	})
}
