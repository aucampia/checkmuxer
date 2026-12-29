package cli

import (
	"bytes"
	"runtime/debug"
	"testing"
)

func TestBuildVersion(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"no build info", nil, false, "(devel)"},
		{"no version", &debug.BuildInfo{}, true, "(devel)"},
		{"a tag", &debug.BuildInfo{Main: debug.Module{Version: "v1.2.3"}}, true, "v1.2.3"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := buildVersion(tt.info, tt.ok); got != tt.want {
				t.Errorf("buildVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAFalseVersionFlagRunsTheCommand(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"false", "0", "off"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			// end of a check run never begun does nothing, and quietly.
			code := Main([]string{"--version=" + value, "end", "--state-dir", t.TempDir(), "docs", "0"}, Env{
				Stdout: &stdout,
				Stderr: &stderr,
				Lookup: func(string) (string, bool) { return "", false },
			})
			if code != 0 || stdout.Len() != 0 {
				t.Errorf("exit code = %d, stdout = %q, stderr = %s", code, stdout.String(), stderr.String())
			}
		})
	}
}
