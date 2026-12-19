package spec_test

import (
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestCommandsWithSubcommandsShowTheirHelp(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		args []string
		want []string
	}{
		{nil, []string{"Usage: checkmuxer <command>", "run <command>", "finalize", "github app setup", "github fake run", "github fake serve"}},
		{[]string{"github"}, []string{"Usage: checkmuxer github <command>", "github app setup", "github fake run", "github fake serve"}},
		{[]string{"github", "app"}, []string{
			"Usage: checkmuxer github app <command>", "github app create", "github app install", "github app uninstall",
			"github app delete", "github app key list", "github app key rotate", "github app key forget", "github app setup",
		}},
		{[]string{"github", "app", "key"}, []string{"Usage: checkmuxer github app key <command>", "github app key list", "github app key rotate", "github app key forget"}},
		{[]string{"github", "fake"}, []string{"Usage: checkmuxer github fake <command>", "github fake run", "github fake serve"}},
	} {
		t.Run(strings.Join(append([]string{"checkmuxer"}, tt.args...), " "), func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, tt.args...)
			if res.ExitCode != 0 || res.Stderr != "" {
				t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
			}

			for _, w := range tt.want {
				if !strings.Contains(res.Stdout, w) {
					t.Errorf("stdout lacks %q:\n%s", w, res.Stdout)
				}
			}
		})
	}
}

func TestAnUnknownCommandIsAnError(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "github", "bogus")
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "bogus") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}
}

func TestACommandWithArgumentsRunsRatherThanShowingHelp(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "end", "docs", "0")
	if res.ExitCode != 0 || res.Stdout != "" {
		t.Errorf("exit code = %d, stdout = %s", res.ExitCode, res.Stdout)
	}
}
