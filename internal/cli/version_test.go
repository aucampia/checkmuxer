package cli

import (
	"bytes"
	"runtime/debug"
	"strings"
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

// versionMain runs checkmuxer with args, in an empty environment.
func versionMain(args ...string) (code int, stdout, stderr string) {
	var out, errs bytes.Buffer

	code = Main(args, Env{
		Stdout: &out,
		Stderr: &errs,
		Lookup: func(string) (string, bool) { return "", false },
	})

	return code, out.String(), errs.String()
}

func TestAFalseVersionFlagRunsTheCommand(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"false", "0", "off"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			// end of a check run never begun does nothing, and quietly.
			code, stdout, stderr := versionMain("--version="+value, "end", "--state-dir", t.TempDir(), "docs", "0")
			if code != 0 || stdout != "" {
				t.Errorf("exit code = %d, stdout = %q, stderr = %s", code, stdout, stderr)
			}
		})
	}
}

func TestAFalseVersionFlagLeavesAGroupItsHelp(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--version=false"}, {"--version=false", "github"}, {"--version", "--version=false"}} {
		code, stdout, stderr := versionMain(args...)
		if code != 0 || !strings.Contains(stdout, "Usage: checkmuxer") {
			t.Errorf("%v: exit code = %d, stdout = %q, stderr = %s", args, code, stdout, stderr)
		}
	}
}

func TestARepeatedVersionFlagPrintsTheVersionOnce(t *testing.T) {
	t.Parallel()

	_, once, _ := versionMain("--version")

	code, twice, stderr := versionMain("--version", "--version")
	if code != 0 || once == "" || twice != once {
		t.Errorf("exit code = %d, stdout = %q, want %q, stderr = %s", code, twice, once, stderr)
	}
}
