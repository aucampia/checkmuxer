package spec_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// writing is a command that prints to stdout and stderr, then writes
// content to the file report, in its directory, and exits with code.
func writing(t *testing.T, content, report string, code int) []string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "content")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return []string{"sh", "-c", `echo "stdout from the tool"; echo "stderr from the tool" >&2; cp "$1" "$2"; exit "$3"`,
		"sh", path, report, strconv.Itoa(code)}
}

func TestRunFindingsFileAnnotatesAndUploadsTheFile(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	doc := sarif(sarifResult{"E1", "error", "src/a.go", "broken", 3, 4})

	args := append([]string{"run", "--findings-format", "sarif", "--findings-file", "build/lint.sarif", "--code-scanning", "--name", "lint", "--"},
		writing(t, doc, "build/lint.sarif", 0)...)
	if err := os.Mkdir(filepath.Join(dir, "build"), 0o700); err != nil {
		t.Fatal(err)
	}

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1, since the command exited 0 with findings: %+v", res.ExitCode, res)
	}

	if res.Stdout != "stdout from the tool\n" {
		t.Errorf("stdout = %q, want the command's own, untouched", res.Stdout)
	}

	run := onlyCheckRun(t, fake)
	if run.Conclusion != "failure" || !strings.Contains(run.Output.Summary, "1 finding") {
		t.Errorf("check run = %+v, want a failure with 1 finding", run)
	}

	for _, want := range []string{"src/a.go:3", "stdout from the tool", "stderr from the tool"} {
		if !strings.Contains(run.Output.Text, want) {
			t.Errorf("text = %q, want it to hold %q", run.Output.Text, want)
		}
	}

	if len(run.Annotations) != 1 || run.Annotations[0].Path != "src/a.go" || run.Annotations[0].StartLine != 3 {
		t.Errorf("annotations = %+v, want one at src/a.go line 3", run.Annotations)
	}

	if ups := fake.SARIFUploads(); len(ups) != 1 || !strings.Contains(string(ups[0].SARIF), "broken") {
		t.Errorf("SARIF uploads = %+v, want the file uploaded", ups)
	}
}

// Checkstyle and PMD, as Maven and Gradle run them, write SARIF to a file,
// naming each file by an absolute file: URI, Checkstyle's with one slash.
// Their files here were written by Checkstyle 14.5.0 and PMD 7.17.0 for an
// empty catch block, with the workspace's path taken out.
func TestRunFindingsFileReadsCheckstyleAndPMD(t *testing.T) {
	t.Parallel()

	for _, file := range []string{"checkstyle.sarif", "pmd.sarif.json"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			env, dir := workspace(t, spec.ActionsEnv(t, fake))
			doc := strings.ReplaceAll(spec.RepoFile(t, "tests/spec/testdata/sarif/"+file), "@WORKSPACE@", dir)

			args := append([]string{"run", "--findings-format", "sarif", "--findings-file", file, "--code-scanning", "--name", "lint", "--"},
				writing(t, doc, file, 1)...)
			spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

			run := onlyCheckRun(t, fake)
			if run.Conclusion != "failure" || len(run.Annotations) != 1 {
				t.Fatalf("check run = %+v, want a failure with one annotation", run)
			}

			if a := run.Annotations[0]; a.Path != "src/main/java/com/example/greeter/Greeter.java" || a.StartLine != 26 ||
				!strings.Contains(strings.ToLower(a.Message), "empty catch block") {
				t.Errorf("annotation = %+v, want the empty catch block at Greeter.java line 26", a)
			}

			if ups := fake.SARIFUploads(); len(ups) != 1 {
				t.Errorf("SARIF uploads = %d, want the file uploaded", len(ups))
			}
		})
	}
}

func TestRunFindingsFileReadsGitLabCodeQuality(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))
	doc := `[{"description": "blocks", "check_name": "B", "fingerprint": "1", "severity": "blocker", "location": {"path": "a.py", "lines": {"begin": 2}}}]`

	args := append([]string{"run", "--findings-format", "gitlab", "--findings-file", "quality.json", "--name", "typecheck", "--"},
		writing(t, doc, "quality.json", 0)...)
	spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir}, args...)

	if run := onlyCheckRun(t, fake); len(run.Annotations) != 1 || run.Annotations[0].Path != "a.py" {
		t.Errorf("annotations = %+v, want one on a.py", run.Annotations)
	}
}

func TestRunFindingsFileMissingFailsTheCheck(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir},
		"run", "--findings-format", "sarif", "--findings-file", "lint.sarif", "--name", "lint", "--", "true")

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1, since the command exited 0 without writing the file", res.ExitCode)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" || !strings.Contains(run.Output.Summary, "The findings file lint.sarif isn't sarif: the command didn't write it") {
		t.Errorf("check run = %+v, want a failure saying lint.sarif wasn't written", run)
	}
}

func TestRunFindingsFileOlderThanTheCommandCountsAsMissing(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env, dir := workspace(t, spec.ActionsEnv(t, fake))

	stale := filepath.Join(dir, "lint.sarif")
	if err := os.WriteFile(stale, []byte(sarif()), 0o600); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: dir},
		"run", "--findings-format", "sarif", "--findings-file", "lint.sarif", "--name", "lint", "--", "true")

	if res.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1, as for a file that wasn't written", res.ExitCode)
	}

	if run := onlyCheckRun(t, fake); run.Conclusion != "failure" {
		t.Errorf("conclusion = %q, want failure, though the stale file has no findings", run.Conclusion)
	}

	if _, err := os.Stat(stale); err != nil {
		t.Errorf("the stale file is gone: %v", err)
	}
}

func TestRunFindingsFileOutsideActionsPrintsTheFindings(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	doc := sarif(sarifResult{"E1", "error", "src/a.go", "broken", 3, 3})

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t), Dir: dir},
		append([]string{"run", "--findings-format", "sarif", "--findings-file", "lint.sarif", "--name", "lint", "--"},
			writing(t, doc, "lint.sarif", 0)...)...)

	if res.ExitCode != 1 || res.Stdout != "stdout from the tool\n" || !strings.Contains(res.Stderr, "src/a.go:3") {
		t.Errorf("result = %+v, want exit code 1, the command's stdout, and the findings on stderr", res)
	}
}

func TestRunFindingsFileNeedsFindingsFormat(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "run", "--findings-file", "lint.sarif", "--", "true")
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "--findings-file needs --findings-format") {
		t.Errorf("result = %+v, want a usage error", res)
	}
}

func TestRunFormatIsNoLongerAccepted(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "run", "--format", "sarif", "--", "true")
	if res.ExitCode != 2 || !strings.Contains(res.Stderr, "--format") {
		t.Errorf("result = %+v, want a usage error naming --format", res)
	}
}
