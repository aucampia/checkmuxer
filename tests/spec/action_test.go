package spec_test

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestActionOnlyPassesInputsAndOutputs(t *testing.T) {
	t.Parallel()

	action := spec.Action(t)
	if action.Runs.Using != "composite" || len(action.Runs.Steps) != 1 {
		t.Fatalf("action.yml is %q with %d steps, want composite with one", action.Runs.Using, len(action.Runs.Steps))
	}

	step := action.Runs.Steps[0]
	if step.Uses != "" || step.Shell != "bash" || step.Run != `bash "${GITHUB_ACTION_PATH}/scripts/setup-action.sh"` {
		t.Errorf("step uses %q and runs %q in %q, want only the script, in bash", step.Uses, step.Run, step.Shell)
	}

	env := map[string]string{"INPUT_VERSION": "${{ inputs.version }}", "GH_TOKEN": "${{ inputs.token }}", "GH_HOST": "github.com"}
	if !maps.Equal(step.Env, env) {
		t.Errorf("step's environment = %q, want %q", step.Env, env)
	}

	if len(action.Inputs) != 2 || action.Inputs["version"].Required || action.Inputs["token"].Required ||
		action.Inputs["token"].Default != "${{ github.server_url == 'https://github.com' && github.token || '' }}" {
		t.Errorf("inputs = %+v, want an optional version and an optional token, github.token by default on github.com only", action.Inputs)
	}

	if len(action.Outputs) != 2 {
		t.Errorf("outputs = %+v, want version and path", action.Outputs)
	}

	for _, name := range []string{"version", "path"} {
		if got, want := action.Outputs[name].Value, "${{ steps."+step.ID+".outputs."+name+" }}"; got != want {
			t.Errorf("output %s = %q, want %q", name, got, want)
		}
	}
}

func TestActionInstallsItsDefaultVersion(t *testing.T) {
	t.Parallel()

	version := releaseVersion(t)

	res := spec.RunAction(t, spec.ActionRun{Binary: "v" + version})
	if res.ExitCode != 0 || len(res.Outputs) != 2 || res.Outputs[0] != "version=v"+version {
		t.Errorf("exit code = %d, outputs = %q: %s", res.ExitCode, res.Outputs, res.Output)
	}
}

func TestActionInstallsTheVerifiedRelease(t *testing.T) {
	t.Parallel()

	for _, version := range []string{"1.2.3", "v1.2.3"} {
		res := spec.RunAction(t, spec.ActionRun{Version: version, Binary: "v1.2.3"})
		if res.ExitCode != 0 || len(res.Path) != 1 || len(res.GHCalls) != 2 {
			t.Fatalf("%s: exit code = %d, PATH = %q, gh calls = %q: %s", version, res.ExitCode, res.Path, res.GHCalls, res.Output)
		}

		binary := res.Path[0] + "/checkmuxer"
		if want := []string{"version=v1.2.3", "path=" + binary}; !slices.Equal(res.Outputs, want) {
			t.Errorf("%s: outputs = %q, want %q", version, res.Outputs, want)
		}

		if info, err := os.Stat(binary); !strings.HasPrefix(binary, "/") || err != nil || info.Mode()&0o100 == 0 {
			t.Errorf("%s: %s isn't an executable at an absolute path: %v", version, binary, err)
		}

		verify := res.GHCalls[1]
		for _, want := range []string{
			"attestation verify ",
			" --repo aucampia/checkmuxer ",
			" --signer-workflow aucampia/checkmuxer/.github/workflows/release.yml ",
			" --source-ref refs/heads/main",
		} {
			if !strings.Contains(verify, want) {
				t.Errorf("%s: gh %s lacks %q", version, verify, want)
			}
		}

		if !slices.Equal(res.Runs, []string{"--version"}) || res.Env != nil {
			t.Errorf("%s: ran checkmuxer %q and set %q, want only --version and nothing", version, res.Runs, res.Env)
		}
	}
}

func TestActionDownloadsTheArchiveOfTheRunnersPlatform(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ os, arch, platform string }{
		{"Linux", "X64", "linux_amd64"},
		{"Linux", "ARM64", "linux_arm64"},
		{"macOS", "X64", "darwin_amd64"},
		{"macOS", "ARM64", "darwin_arm64"},
	} {
		res := spec.RunAction(t, spec.ActionRun{Version: "1.2.3", Binary: "v1.2.3", OS: c.os, Arch: c.arch})
		want := "release download v1.2.3 --repo aucampia/checkmuxer --pattern checkmuxer_1.2.3_" + c.platform + ".tar.gz "

		if res.ExitCode != 0 || len(res.GHCalls) == 0 || !strings.HasPrefix(res.GHCalls[0], want) {
			t.Errorf("%s %s: exit code = %d, gh calls = %q, want %q first: %s", c.os, c.arch, res.ExitCode, res.GHCalls, want, res.Output)
		}
	}
}

func TestActionRefusesAndAddsNothingToPATH(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		run  spec.ActionRun
		says string
		ran  bool
	}{
		"a refused attestation":   {run: spec.ActionRun{RefuseAttestation: true}, says: "attestation"},
		"another version":         {run: spec.ActionRun{Binary: "v1.2.4"}, says: "v1.2.4, not v1.2.3", ran: true},
		"no token":                {run: spec.ActionRun{NoToken: true}, says: "github.com token"},
		"no gh":                   {run: spec.ActionRun{NoGH: true}, says: "gh"},
		"a Windows runner":        {run: spec.ActionRun{OS: "Windows"}, says: "Linux and macOS runners, on X64 and ARM64"},
		"a 32-bit runner":         {run: spec.ActionRun{Arch: "X86"}, says: "Linux and macOS runners, on X64 and ARM64"},
		"latest":                  {run: spec.ActionRun{Version: "latest"}, says: "exact release"},
		"a range":                 {run: spec.ActionRun{Version: "^1.2.3"}, says: "exact release"},
		"a partial version":       {run: spec.ActionRun{Version: "1.2"}, says: "exact release"},
		"a prerelease":            {run: spec.ActionRun{Version: "v1.2.3-rc.1"}, says: "exact release"},
		"a download that goes on": {run: spec.ActionRun{DownloadFailures: 100}, says: "failed 4 times"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if c.run.Version == "" {
				c.run.Version = "1.2.3"
			}

			if c.run.Binary == "" {
				c.run.Binary = "v1.2.3"
			}

			res := spec.RunAction(t, c.run)
			if res.ExitCode == 0 || !strings.Contains(res.Output, "::error::") || !strings.Contains(res.Output, c.says) {
				t.Errorf("exit code = %d, output = %q, want an error saying %q", res.ExitCode, res.Output, c.says)
			}

			if c.run.NoToken && res.GHCalls != nil {
				t.Errorf("gh calls = %q, want none without a token", res.GHCalls)
			}

			if res.Path != nil || res.Outputs != nil || (res.Runs != nil) != c.ran {
				t.Errorf("PATH = %q, outputs = %q, ran checkmuxer %q", res.Path, res.Outputs, res.Runs)
			}
		})
	}
}

func TestActionRetriesAFailedDownloadAndVerification(t *testing.T) {
	t.Parallel()

	res := spec.RunAction(t, spec.ActionRun{Version: "1.2.3", Binary: "v1.2.3", DownloadFailures: 2, VerifyFailures: 2})
	if res.ExitCode != 0 || len(res.Path) != 1 {
		t.Errorf("exit code = %d, PATH = %q, gh calls = %q: %s", res.ExitCode, res.Path, res.GHCalls, res.Output)
	}
}
