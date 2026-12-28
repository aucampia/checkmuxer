package main

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// wantError checks that err says each of wants.
func wantError(t *testing.T, err error, wants ...string) {
	t.Helper()

	if err == nil {
		t.Fatalf("no error, want one saying %q", wants)
	}

	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q in it", err, want)
		}
	}
}

func TestTheCommandsExitStatus(t *testing.T) {
	tool := buildTool(t)

	for _, tt := range []struct {
		args   []string
		exit   int
		stderr string
	}{
		{[]string{"strip"}, 1, "branchcover: strip: no profile given\n"},
		// The tool has said why it failed.
		{[]string{"toolexec", "sh", "-c", "exit 3"}, 3, ""},
		{[]string{"toolexec", "--plan=x", "sh", "-c", "echo why >&2; exit 4"}, 4, "why\n"},
	} {
		var stderr bytes.Buffer

		cmd := exec.CommandContext(t.Context(), tool, tt.args...)
		cmd.Stderr = &stderr

		err := cmd.Run()

		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exit.ExitCode() != tt.exit || stderr.String() != tt.stderr {
			t.Errorf("%q: got %v, %q; want exit %d, %q", tt.args, err, &stderr, tt.exit, tt.stderr)
		}
	}
}

func TestUnknownFlagsAreRefused(t *testing.T) {
	for _, command := range []string{"", "prepare", "strip", "toolexec"} {
		args := append(strings.Fields(command), "--bogus")
		wantError(t, run(t.Context(), args, io.Discard), "bogus")
	}
}

func TestPrepareFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module m\n")
	writeFile(t, filepath.Join(root, "p.go"), "package p\n")
	writeFile(t, filepath.Join(root, "only", "p_test.go"), "package only\n")
	writeFile(t, filepath.Join(root, "file"), "")

	_, err := prepare(t.Context(), filepath.Join(root, "none"), nil, []string{"."})
	wantError(t, err, "no such file or directory")

	// A module with no packages, and a package with only tests.
	bare := t.TempDir()
	writeFile(t, filepath.Join(bare, "go.mod"), "module bare\n")

	for dir, pattern := range map[string]string{bare: "./...", root: "./only"} {
		_, err = prepare(t.Context(), dir, nil, []string{pattern})
		wantError(t, err, "no Go files in "+pattern)
	}

	t.Chdir(root)

	wantError(t, run(t.Context(), []string{"prepare", "--plan", "plan", "./none"}, io.Discard), "none")
	wantError(t, run(t.Context(), []string{"prepare", "--plan", filepath.Join("file", "plan"), "."}, io.Discard), "file", "not a directory")
}

// A package of no main module is planned under its own path, with no module to
// take off the names in the report.
func TestPrepareOfAPackageOutsideTheMainModule(t *testing.T) {
	for _, pkg := range []string{"unicode/utf8", "golang.org/x/exp/typeparams"} {
		p, err := prepare(t.Context(), ".", nil, []string{pkg})
		if err != nil {
			t.Fatal(err)
		}

		elsewhere := func(name string) bool { return !strings.HasPrefix(name, pkg+"/") }
		if p.Module != "" || len(p.Files) == 0 || slices.ContainsFunc(slices.Collect(maps.Keys(p.Files)), elsewhere) {
			t.Errorf("%s: module %q, files %q", pkg, p.Module, slices.Collect(maps.Keys(p.Files)))
		}
	}
}

func TestAnIndentedLineDirectiveInACommentBlockIsRefused(t *testing.T) {
	_, err := planSource(t, "package p\n\nfunc f() {\n\t/*line other.y:100:1*/\n}\n")
	wantError(t, err, "p.go:4")
}

// A fallthrough with an empty statement after it still enters the next clause,
// whose value is then counted by itself.
func TestAnEmptyStatementAfterAFallthrough(t *testing.T) {
	planned, err := planSource(t, "package p\n\nfunc f(n int) {\n\tswitch n {\n\tcase 1:\n\t\tfallthrough\n\t\t;\n\tcase 2:\n\t}\n}\n")
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(planned.Branches, func(b plannedBranch) bool { return b.Kind == "case-value" && b.Detail == "2" }) {
		t.Errorf("got %+v, want case-value 2", planned.Branches)
	}
}

func TestASourceWithoutAFinalNewline(t *testing.T) {
	planned, err := planSource(t, "package p\n\nfunc f(a, b bool) bool { return a && b }")
	if err != nil {
		t.Fatal(err)
	}

	// Without a newline added, the first helper would follow the source's last
	// brace on its line, which isn't Go.
	if _, err := parser.ParseFile(token.NewFileSet(), "p.go", finishMarkers(string(planned.Rewritten)), 0); err != nil {
		t.Errorf("%v:\n%s", err, planned.Rewritten)
	}
}

func TestReportFails(t *testing.T) {
	p, profile, config := module(t)
	planPath := writePlan(t, p)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	writeFile(t, file, "")

	written := func(name, content string) string {
		path := filepath.Join(dir, name)
		writeFile(t, path, content)

		return path
	}

	for name, tt := range map[string]struct {
		args  []string
		cause string
	}{
		"no-plan":     {[]string{"--plan", filepath.Join(dir, "no-plan"), "--profile", profile}, "no such file"},
		"bad-plan":    {[]string{"--plan", written("bad-plan", "{"), "--profile", profile}, "unexpected end of JSON input"},
		"bad-yaml":    {[]string{"--plan", planPath, "--profile", profile, "--config", written("bad-yaml", "{")}, "yaml:"},
		"bad-regexp":  {[]string{"--plan", planPath, "--profile", profile, "--config", written("bad-regexp", "exclude:\n  paths: ['(']\n")}, "error parsing regexp"},
		"no-profile":  {[]string{"--plan", planPath, "--profile", filepath.Join(dir, "no-profile")}, "no such file"},
		file + "/sum": {[]string{"--plan", planPath, "--profile", profile, "--config", config, "--summary-json", file + "/sum"}, "not a directory"},
	} {
		// The summary's error names the file in its way, not the summary.
		wantError(t, report(tt.args, io.Discard), strings.TrimSuffix(name, "/sum"), tt.cause)
	}

	// A config that excludes nothing leaves every file in.
	var out bytes.Buffer
	if err := report([]string{"--plan", planPath, "--profile", profile, "--config", written("empty.yml", "threshold:\n")}, &out); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "(2/4)") {
		t.Errorf("got %s", &out)
	}
}

// A branch whose block the profile lacks is listed as not measured, and left out
// of the totals.
func TestABranchWithoutItsBlockIsNotMeasured(t *testing.T) {
	var out bytes.Buffer

	total := writeReport(&out, []branch{
		{file: "a.go", line: 1, kind: "case", unmeasured: true},
		{file: "a.go", line: 2, kind: "cond-true", detail: "a", unmeasured: true},
		{file: "a.go", line: 3, kind: "case", count: 1},
	})

	want := "a.go:1: case not measured\na.go:2: cond-true (a) not measured\n100.0% (1/1) .\nTotal branch coverage: 100.0% (1/1)\n"
	if out.String() != want || total.Total != 1 {
		t.Errorf("got %q, %+v", &out, total)
	}

	p := &plan{Files: map[string]*filePlan{"a.go": {Branches: []plannedBranch{
		{Line: 2, Kind: "case", Block: &span{position{2, 1}, position{3, 1}}},
	}}}}
	profile := filepath.Join(t.TempDir(), "profile")
	writeFile(t, profile, "mode: atomic\na.go:8.1,9.1 1 1\n")

	branches, err := measure(p, profile, nil)
	if err != nil {
		t.Fatal(err)
	}

	if want := []branch{{file: "a.go", line: 2, kind: "case", unmeasured: true}}; !slices.Equal(branches, want) {
		t.Errorf("got %+v", branches)
	}
}

// A profile with another number of helpers is of another build.
func TestAProfileWithFewerHelpersIsRefused(t *testing.T) {
	p, profile, _ := module(t)

	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	lines := slices.DeleteFunc(slices.Collect(strings.Lines(string(data))), func(line string) bool {
		return strings.HasPrefix(line, "example.com/m/p/p.go:8.")
	})
	writeFile(t, profile, strings.Join(lines, ""))

	_, err = measure(p, profile, nil)
	wantError(t, err, "p/p.go", "another plan")
	wantError(t, strip(p, []string{profile}), "another plan")
}

func TestStripCommand(t *testing.T) {
	p, profile, _ := module(t)
	planPath := writePlan(t, p)

	empty := filepath.Join(t.TempDir(), "empty")
	writeFile(t, empty, "mode: atomic\n")

	if err := run(t.Context(), []string{"strip", "--plan", planPath, profile, empty}, io.Discard); err != nil {
		t.Fatal(err)
	}

	// The blocks of the source's lines stay, and the helpers', after them, go.
	var kept []string

	for _, line := range sortedLines(t, profile) {
		block, _, _ := strings.Cut(line, ",")
		kept = append(kept, strings.TrimSpace(block))
	}

	want := []string{
		"example.com/m/p/p.go:4.2", "example.com/m/p/p.go:5.3",
		"example.com/m/q/q.go:4.2", "example.com/m/q/q.go:5.3", "mode: atomic",
	}
	if !slices.Equal(kept, want) {
		t.Errorf("got %q, want %q", kept, want)
	}

	if got := sortedLines(t, empty); !slices.Equal(got, []string{"mode: atomic\n"}) {
		t.Errorf("the empty profile became %q", got)
	}
}

func TestStripFailsWhereItCannotWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}

	dir := t.TempDir()
	locked := filepath.Join(dir, "profile")
	p, fresh, _ := module(t)

	data, err := os.ReadFile(fresh)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, locked, string(data))

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	wantError(t, strip(p, []string{locked}), "permission denied")
}

// fakeCover writes a script that toolexec takes for cover.
func fakeCover(t *testing.T, script string) string {
	t.Helper()

	cover := filepath.Join(t.TempDir(), "cover")
	if err := os.WriteFile(cover, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	return cover
}

// coverRun is a package's source, its plan and the arguments go gives cover
// for it.
type coverRun struct {
	source, list, planPath string
	args                   []string
}

func newCoverRun(t *testing.T, content string) coverRun {
	t.Helper()

	dir := t.TempDir()
	source := filepath.Join(dir, "p.go")
	writeFile(t, source, content)

	planned := &filePlan{Path: source, Hash: hash([]byte(content)), Rewritten: []byte(content)}
	if strings.Contains(content, "DO NOT EDIT") {
		planned.Rewritten = nil
	}

	list := filepath.Join(dir, "list")

	return coverRun{
		source: source, list: list, planPath: writePlan(t, &plan{Files: map[string]*filePlan{"p.go": planned}}),
		args: []string{"-outfilelist", list, source},
	}
}

func (r coverRun) toolexec(t *testing.T, cover string, args ...string) error {
	t.Helper()

	return toolexec(t.Context(), append([]string{"--plan", r.planPath, cover}, args...), io.Discard)
}

func TestToolexecRunsCover(t *testing.T) {
	succeed := fakeCover(t, "exit 0")

	// The main of a package's tests is run without reading the plan.
	if err := (coverRun{planPath: filepath.Join(t.TempDir(), "none")}).toolexec(t, succeed, "-mode", "testmain"); err != nil {
		t.Errorf("testmain: %v", err)
	}

	for _, args := range [][]string{{"-mode"}, {"-outfilelist"}} {
		if err := (coverRun{planPath: writePlan(t, &plan{})}).toolexec(t, succeed, args...); err != nil {
			t.Errorf("%q: %v", args, err)
		}
	}

	// A generated file is given to cover as it is, and nothing is completed.
	generated := newCoverRun(t, "// Code generated by x. DO NOT EDIT.\n\npackage p\n")
	if err := generated.toolexec(t, succeed, append(generated.args, "not-go")...); err != nil {
		t.Error(err)
	}

	r := newCoverRun(t, "package p\n")
	if err := r.toolexec(t, succeed, "-outfilelist", r.list); err != nil {
		t.Error(err)
	}
}

func TestToolexecFails(t *testing.T) {
	succeed := fakeCover(t, "exit 0")

	for name, tt := range map[string]struct {
		spoil func(t *testing.T, r *coverRun) (cover string)
		// want are what the error says.
		want []string
	}{
		"no plan": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			r.planPath = filepath.Join(filepath.Dir(r.planPath), "none")

			return succeed
		}, []string{"none"}},
		"a source that is gone": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			if err := os.Remove(r.source); err != nil {
				t.Fatal(err)
			}

			return succeed
		}, []string{"p.go", "no such file"}},
		"a copy that can't be written": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			writeFile(t, filepath.Join(filepath.Dir(r.list), "branchcover"), "")

			return succeed
		}, []string{"branchcover", "not a directory"}},
		"cover failing": {func(t *testing.T, _ *coverRun) string {
			t.Helper()

			return fakeCover(t, "exit 5")
		}, []string{"exit status 5"}},
		"cover's version failing": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			r.args = []string{"-V=full"}

			return fakeCover(t, "exit 6")
		}, []string{"exit status 6"}},
		"no list of files": {func(*testing.T, *coverRun) string { return succeed }, []string{"/list: no such file"}},
		"a list that lacks the file": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			writeFile(t, r.list, "")

			return succeed
		}, []string{"completed 0 of 1 files"}},
		"a file the list names that isn't there": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			writeFile(t, r.list, r.list+".none\n")

			return succeed
		}, []string{"list.none"}},
		"a file that can't be completed": {func(t *testing.T, r *coverRun) string {
			t.Helper()
			locked := filepath.Join(t.TempDir(), "locked")
			out := filepath.Join(locked, "p.cover.go")
			copied := filepath.Join(filepath.Dir(r.list), "branchcover", "p.go")
			writeFile(t, out, "//line "+copied+":1:1\npackage p\n")
			writeFile(t, r.list, out+"\n")

			if err := os.Chmod(locked, 0o500); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() {
				if err := os.Chmod(locked, 0o700); err != nil {
					t.Error(err)
				}
			})

			return succeed
		}, []string{"permission denied"}},
	} {
		t.Run(name, func(t *testing.T) {
			if slices.Contains(tt.want, "permission denied") && os.Geteuid() == 0 {
				t.Skip("root writes in a read-only directory")
			}

			r := newCoverRun(t, "package p\n")
			cover := tt.spoil(t, &r)
			wantError(t, r.toolexec(t, cover, r.args...), tt.want...)
		})
	}
}
