package spec_test

import (
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestAMalformedOptionValueIsAUsageError(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"github", "fake", "run", "--addr", "127.0.0.1", "--", "true"},
		{"github", "fake", "run", "--repo", "octo", "--", "true"},
		{"github", "fake", "run", "--head-sha", "abc123", "--", "true"},
		{"github", "fake", "run", "--fail", "GET x", "--", "true"},
		{"github", "fake", "run", "-e", "NAME", "--", "true"},
		{"github", "app", "install", "--repo", "octo"},
		{"github", "app", "install", "--repo", "octo/repo", "--id", "0"},
		{"github", "app", "delete", "--hostname", "https://github.com"},
		{"github", "app", "key", "forget", "--fingerprint", "SHA256:abc"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, args...)
			if res.ExitCode != 2 {
				t.Errorf("exit code = %d, want 2, stderr = %s", res.ExitCode, res.Stderr)
			}
		})
	}
}

func TestAMalformedHeadSHAIsWarnedOfAndTurnsReportingOff(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_HEAD_SHA", "abc123")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_HEAD_SHA") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	if runs := fake.CheckRuns(); len(runs) != 0 {
		t.Errorf("check runs = %v, want none", runs)
	}
}
