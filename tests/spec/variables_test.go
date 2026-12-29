package spec_test

import (
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestColourComesFromTheOptionThenTheVariable(t *testing.T) {
	t.Parallel()

	// A warning, so there is something to colour.
	local := spec.LocalEnv(t).With("CHECKMUXER_DRY_RUN", badDryRun)

	for _, tt := range []struct {
		name   string
		env    spec.Env
		args   []string
		colour bool
	}{
		{"the variable", local.With("CHECKMUXER_COLOR", "always"), nil, true},
		{"the variable, over NO_COLOR", local.With("CHECKMUXER_COLOR", "always", "NO_COLOR", "1"), nil, true},
		{"the variable, with space around it", local.With("CHECKMUXER_COLOR", " always "), nil, true},
		{"a blank variable", local.With("CHECKMUXER_COLOR", "  "), nil, false},
		{"the option, over the variable", local.With("CHECKMUXER_COLOR", "always"), []string{"--color", "never"}, false},
		{"the option's default, over the variable", local.With("CHECKMUXER_COLOR", "always"), []string{"--color", "auto"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: tt.env}, append(tt.args, "run", "--name", "lint", "--", "true")...)
			if res.ExitCode != 0 || hasColour(res.Stderr) != tt.colour {
				t.Errorf("exit code = %d, stderr = %q, want colour: %v", res.ExitCode, res.Stderr, tt.colour)
			}
		})
	}
}

func TestABadColourVariableIsWarnedOfAndLeftOut(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_COLOR", "Always")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_COLOR") || hasColour(res.Stderr) {
		t.Errorf("exit code = %d, stderr = %q", res.ExitCode, res.Stderr)
	}
}

func TestHelpNamesTheVariables(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "run", "--help")
	if !strings.Contains(res.Stdout, "$CHECKMUXER_COLOR") {
		t.Errorf("stdout = %s", res.Stdout)
	}
}
