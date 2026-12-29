package spec_test

import (
	"debug/buildinfo"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestVersionPrintsTheVersionGoRecordedInTheBinary(t *testing.T) {
	t.Parallel()

	info, err := buildinfo.ReadFile(spec.Binary())
	if err != nil {
		t.Fatal(err)
	}

	want := info.Main.Version
	if want == "" {
		want = "(devel)"
	}

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "--version")
	if res.ExitCode != 0 || res.Stderr != "" || res.Stdout != want+"\n" {
		t.Errorf("exit code = %d, stdout = %q, want %q, stderr = %s", res.ExitCode, res.Stdout, want+"\n", res.Stderr)
	}
}
