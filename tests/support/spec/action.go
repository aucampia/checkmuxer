package spec

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

// ActionFile is what action.yml declares.
type ActionFile struct {
	Inputs map[string]struct {
		Required bool
		Default  string
	}
	Outputs map[string]struct{ Value string }
	Runs    struct {
		Using string
		Steps []ActionStep
	}
}

// ActionStep is a step of a composite action.
type ActionStep struct {
	ID, Uses, Shell, Run string
	Env                  map[string]string
}

// Action reads action.yml.
func Action(t *testing.T) ActionFile {
	t.Helper()

	var action ActionFile
	if err := yaml.Unmarshal([]byte(RepoFile(t, "action.yml")), &action); err != nil {
		t.Fatal(err)
	}

	return action
}

// ActionRun says how to run action.yml's step.
type ActionRun struct {
	// Version is the action's version input, its default when empty.
	Version string
	// OS and Arch are RUNNER_OS and RUNNER_ARCH, Linux and X64 when empty.
	OS, Arch string
	// Binary is the version the downloaded checkmuxer reports.
	Binary string
	// DownloadFailures is how many downloads fail before one succeeds.
	DownloadFailures int
	// VerifyFailures is how many verifications fail before one gets an answer.
	VerifyFailures int
	// RefuseAttestation makes the attestation's verification fail.
	RefuseAttestation bool
	// NoToken leaves the token input empty, as its default is outside
	// github.com.
	NoToken bool
	// NoGH leaves gh off PATH.
	NoGH bool
}

// ActionResult is what a run of the install script did.
type ActionResult struct {
	ExitCode int
	Output   string
	// GHCalls are the arguments of each gh call, and Runs those of each run of
	// the downloaded checkmuxer.
	GHCalls, Runs []string
	// Path, Outputs and Env are what it wrote to GITHUB_PATH, GITHUB_OUTPUT and
	// GITHUB_ENV.
	Path, Outputs, Env []string
}

// RunAction runs action.yml's step, with the environment and command it
// declares, a fake gh, a sleep that doesn't, and no other gh on PATH.
func RunAction(t *testing.T, run ActionRun) ActionResult {
	t.Helper()

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	runnerTemp := filepath.Join(dir, "temp")

	for _, d := range []string{bin, runnerTemp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	link := func(target, name string) {
		if err := os.Symlink(target, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}

	for _, tool := range []string{"bash", "cat", "chmod", "grep", "gzip", "mkdir", "mktemp", "tar"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}

		link(path, tool)
	}

	// A script rather than a link to true, which a multicall binary, such as
	// busybox, would run as sleep.
	link(filepath.Join(repoRoot, "tests", "support", "spec", "action", "sleep"), "sleep")

	if !run.NoGH {
		link(filepath.Join(repoRoot, "tests", "support", "spec", "action", "gh"), "gh")
	}

	if run.OS == "" {
		run.OS = "Linux"
	}

	if run.Arch == "" {
		run.Arch = "X64"
	}

	status := 0
	if run.RefuseAttestation {
		status = 1
	}

	file := func(name string) string { return filepath.Join(dir, name) }

	// Read, though only subprocesses use them, so that go test's cache notices
	// a change to them.
	RepoFile(t, "scripts/setup-action.sh")
	RepoFile(t, "tests/support/spec/action/gh")
	RepoFile(t, "tests/support/spec/action/sleep")

	action := Action(t)
	if len(action.Runs.Steps) != 1 {
		t.Fatalf("action.yml has %d steps, not one", len(action.Runs.Steps))
	}

	step := action.Runs.Steps[0]

	if run.Version == "" {
		run.Version = action.Inputs["version"].Default
	}

	// As GitHub Actions runs a step with shell: bash.
	cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "bash"),
		"--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)

	token := "token"
	if run.NoToken {
		token = ""
	}

	inputs := strings.NewReplacer("${{ inputs.version }}", run.Version, "${{ inputs.token }}", token)

	cmd.Env = []string{
		"PATH=" + bin,
		"GITHUB_ACTION_PATH=" + repoRoot,
		"RUNNER_OS=" + run.OS,
		"RUNNER_ARCH=" + run.Arch,
		"RUNNER_TEMP=" + runnerTemp,
		"GITHUB_PATH=" + file("path"),
		"GITHUB_OUTPUT=" + file("output"),
		"GITHUB_ENV=" + file("env"),
		"FAKE_GH_LOG=" + file("gh.log"),
		"FAKE_CHECKMUXER_LOG=" + file("checkmuxer.log"),
		"FAKE_VERSION=" + run.Binary,
		"FAKE_DOWNLOAD_FAILURES=" + strconv.Itoa(run.DownloadFailures),
		"FAKE_VERIFY_FAILURES=" + strconv.Itoa(run.VerifyFailures),
		"FAKE_ATTESTATION_STATUS=" + strconv.Itoa(status),
	}

	for name, value := range step.Env {
		cmd.Env = append(cmd.Env, name+"="+inputs.Replace(value))
	}

	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}

	lines := func(name string) []string {
		data, err := os.ReadFile(file(name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}

		if len(data) == 0 {
			return nil
		}

		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}

	return ActionResult{
		ExitCode: cmd.ProcessState.ExitCode(),
		Output:   string(out),
		GHCalls:  lines("gh.log"),
		Runs:     lines("checkmuxer.log"),
		Path:     lines("path"),
		Outputs:  lines("output"),
		Env:      lines("env"),
	}
}

// ReleaseNotes runs task release:notes for the tag and commit, with body as the
// release's notes, and returns what it prints.
func ReleaseNotes(t *testing.T, tag, sha, body string) string {
	t.Helper()

	// For go test's cache, as in RunAction.
	RepoFile(t, "Taskfile.yml")
	RepoFile(t, "tasks/release.yml")
	RepoFile(t, ".github/release-notes-install.md")

	release := filepath.Join(t.TempDir(), "release.json")
	if err := os.WriteFile(release, []byte(`{"body":`+strconv.Quote(body)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), "task", "release:notes", "TAG="+tag, "SHA="+sha, "RELEASE="+release)
	cmd.Dir = repoRoot

	out, err := cmd.Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("task release:notes: %v: %s", err, exit.Stderr)
		}

		t.Fatal(err)
	}

	return string(out)
}
