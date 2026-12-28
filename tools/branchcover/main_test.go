package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

const fixture = "testdata/fixture"

func command(t *testing.T, dir, name string, args ...string) {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

// buildTool builds branchcover, as task test does, but for coverage too when the
// spec tests' checkmuxer is, for the runs of it that the test then makes.
func buildTool(t *testing.T) string {
	t.Helper()

	tool := filepath.Join(t.TempDir(), "branch cover")
	args := append([]string{"build", "-o", tool}, spec.CoverFlags()...)
	command(t, filepath.Join("..", ".."), "go", append(args, "./tools/branchcover")...)

	if dir := os.Getenv(spec.CoverDirVar); dir != "" {
		t.Setenv("GOCOVERDIR", dir)
	}

	return tool
}

// runFixture runs the fixture's tests under real go test and cover, with
// extra arguments, and returns the profile they wrote.
func runFixture(t *testing.T, args ...string) string {
	t.Helper()

	return runModule(t, fixture, args...)
}

func runModule(t *testing.T, dir string, args ...string) string {
	t.Helper()

	data := t.TempDir()
	profile := filepath.Join(t.TempDir(), "cover.out")

	command(t, dir, "go", slices.Concat(
		[]string{"test", "-count=1", "-cover", "-covermode=atomic"}, args, []string{".", "-args", "-test.gocoverdir=" + data})...)
	command(t, dir, "go", "tool", "covdata", "textfmt", "-i="+data, "-o="+profile)

	return profile
}

func toolExecFlag(tool string) string { return fmt.Sprintf("-toolexec='%s' toolexec", tool) }

// wantBranches reads the fixture's want comments, as line: kind=count.
func wantBranches(t *testing.T) []string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(fixture, "fixture.go"))
	if err != nil {
		t.Fatal(err)
	}

	var want []string

	for i, line := range strings.Split(string(data), "\n") {
		if _, list, ok := strings.Cut(line, "// want: "); ok {
			for b := range strings.FieldsSeq(list) {
				want = append(want, fmt.Sprintf("%d: %s", i+1, b))
			}
		}
	}

	return want
}

// TestEveryBranchKind checks what cover and the go command do, as much as
// branchcover: that a Go release changes neither how cover is run nor where
// its blocks start and end.
func TestEveryBranchKind(t *testing.T) {
	branches, err := measure(fixture, runFixture(t, toolExecFlag(buildTool(t))), nil)
	if err != nil {
		t.Fatal(err)
	}

	var got, unmeasured []string

	for _, b := range branches {
		if b.file != "fixture.go" {
			t.Errorf("unexpected branch in %s", b.file)
		}

		if b.unmeasured {
			unmeasured = append(unmeasured, b.kind)

			continue
		}

		got = append(got, fmt.Sprintf("%d: %s=%d", b.line, b.kind, b.count))
	}

	// Those in unevaluated and shadowed.
	if !slices.Equal(unmeasured, append(slices.Repeat([]string{"cond"}, 10), "case-type", "case-type")) {
		t.Errorf("not measured: %q", unmeasured)
	}

	want := wantBranches(t)

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func TestStripGivesThePlainProfile(t *testing.T) {
	// In a new directory, go has no cached build, and so runs the tool.
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}

	// Not in the fixture, as gofmt would part them.
	oneLine := []byte("package fixture; func oneLine(a, b bool) bool { if a && b { return a }; return b }\n" +
		"func oneLineSwitch(v any) { switch v.(type) { case int, string: panics() } }\n")
	if err := os.WriteFile(filepath.Join(dir, "oneline.go"), oneLine, 0o600); err != nil {
		t.Fatal(err)
	}

	stripped, plain := runModule(t, dir, toolExecFlag(buildTool(t))), runModule(t, dir)
	if err := strip(dir, []string{stripped}); err != nil {
		t.Fatal(err)
	}

	got, want := sortedLines(t, stripped), sortedLines(t, plain)
	if !slices.Equal(got, want) {
		t.Errorf("got  %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

func sortedLines(t *testing.T, path string) []string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return slices.Sorted(strings.Lines(string(data)))
}

func TestAPlainBuildIsRefused(t *testing.T) {
	profile := runFixture(t)
	if _, err := measure(fixture, profile, nil); !errors.Is(err, errPlain) {
		t.Errorf("measuring a build without toolexec: %v", err)
	}

	before := sortedLines(t, profile)
	if err := strip(fixture, []string{profile}); err != nil {
		t.Errorf("stripping it: %v", err)
	}

	if !slices.Equal(sortedLines(t, profile), before) {
		t.Error("stripping it changed it")
	}
}

// TestAnotherCoverIsRunAsItIs has a Go release that runs cover another way
// break only the branch coverage, not the build.
func TestAnotherCoverIsRunAsItIs(t *testing.T) {
	args := []string{"-new-flag", "x", "a.go"}

	got, _, err := rewriteArgs(args)
	if err != nil || !slices.Equal(got, args) {
		t.Errorf("got %q, %v; want %q", got, err, args)
	}
}

func TestToolFailureKeepsItsExitCode(t *testing.T) {
	err := toolexec(context.Background(), []string{"sh", "-c", "exit 3"})
	if exit, ok := errors.AsType[exitError](err); !ok || exit.code != 3 {
		t.Errorf("got %v, want exit status 3", err)
	}
}

// module writes a module whose one package has an if that was only true, and
// a profile of it.
func module(t *testing.T) (root, profile string) {
	t.Helper()

	root = t.TempDir()
	source := "package p\n\nfunc f(a bool) {\n\tif a {\n\t\treturn\n\t}\n}\n"

	files := map[string]string{
		"go.mod":     "module example.com/m // Deprecated: a comment is allowed.\n",
		"p/p.go":     source,
		"q/q.go":     source,
		"config.yml": "threshold:\n  total: 80\nexclude:\n  paths:\n    - ^q/\n",
	}

	files["profile"] = "mode: atomic\n"
	for _, name := range []string{"p/p.go", "q/q.go"} {
		result, err := rewrite(name, []byte(source))
		if err != nil {
			t.Fatal(err)
		}

		// The if's block, as wide as the wrapped condition makes it, its
		// body's, and the helpers' for true and false and the stamp.
		stamp := fmt.Sprintf("F:10.%d,10.%d 1 0\n", result.stamp[0], result.stamp[1])
		files["profile"] += strings.ReplaceAll("F:4.2,4.90 1 2\nF:5.3,5.9 1 2\nF:8.1,8.2 1 2\nF:9.1,9.2 1 0\n"+stamp, "F", "example.com/m/"+name)
	}

	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root, filepath.Join(root, "profile")
}

func TestReport(t *testing.T) {
	root, profile := module(t)
	config, summaryPath := filepath.Join(root, "config.yml"), filepath.Join(root, "summary.json")

	var out bytes.Buffer
	if err := report(root, []string{"--profile", profile, "--config", config, "--threshold", "50", "--summary-json", summaryPath}, &out); err != nil {
		t.Fatal(err)
	}

	// q is excluded.
	want := `p/p.go:4: cond-false (a) never taken
 50.0% (1/2) p
Total branch coverage: 50.0% (1/2)
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", &out, want)
	}

	data, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatal(err)
	}

	var got summary
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}

	if (got != summary{Covered: 1, Total: 2, Percent: 50}) {
		t.Errorf("summary: %+v", got)
	}

	if err := report(root, []string{"--profile", profile, "--config", config, "--threshold", "50.1"}, &out); err == nil {
		t.Error("passed below the threshold")
	}

	if err := report(root, []string{"--profile", profile, "--config", filepath.Join(root, "none.yml")}, &out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a config that isn't there: %v", err)
	}
}

func TestAnEmptyProfileFails(t *testing.T) {
	root, _ := module(t)

	empty := filepath.Join(root, "empty")
	if err := os.WriteFile(empty, []byte("mode: atomic\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := report(root, []string{"--profile", empty}, &out); err == nil {
		t.Error("a profile with no branches passed")
	}

	if want := "Total branch coverage: 0.0% (0/0)\n"; out.String() != want {
		t.Errorf("got %q, want %q", &out, want)
	}
}

func TestASetProfileIsRefused(t *testing.T) {
	root, profile := module(t)

	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	set := bytes.Replace(data, []byte("mode: atomic"), []byte("mode: set"), 1)
	if err := os.WriteFile(profile, set, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := measure(root, profile, nil); err == nil {
		t.Error("a profile of mode set was measured")
	}
}

func TestAChangedSourceIsRefused(t *testing.T) {
	root, profile := module(t)
	path := filepath.Join(root, "p", "p.go")

	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Each needs as many counts as before, and the last has as many lines.
	for _, edit := range [][2]string{{"\n\n", "\n"}, {"if a", "if !a"}} {
		if err := os.WriteFile(path, bytes.Replace(source, []byte(edit[0]), []byte(edit[1]), 1), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := measure(root, profile, nil); err == nil {
			t.Errorf("a profile from before %q became %q was measured", edit[0], edit[1])
		}
	}
}

func TestMarkVersion(t *testing.T) {
	for line, want := range map[string]string{
		"cover version go1.27.5\n":                       "cover version go1.27.5 branchcover=h",
		"cover version devel go1.28-abc buildID=aa/bb\n": "cover version devel go1.28-abc buildID=aa/bb-branchcover-h",
	} {
		if got := markVersion(line, "h"); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

func TestAnUnexpectedArgumentFails(t *testing.T) {
	root, profile := module(t)
	if err := report(root, []string{"--profile", profile, "extra", "--threshold", "99"}, &bytes.Buffer{}); err == nil {
		t.Error("the threshold after an unexpected argument was ignored")
	}
}

func TestAMissedBranchIsOneLine(t *testing.T) {
	var out bytes.Buffer

	writeReport(&out, []branch{{file: "a.go", line: 3, kind: "cond-true", detail: "f(func() bool {\n\t\treturn x\n\t})"}})

	if want := "a.go:3: cond-true (f(func() bool { return x })) never taken\n"; !strings.HasPrefix(out.String(), want) {
		t.Errorf("got %q, want it to start with %q", &out, want)
	}
}

func TestASyntaxErrorNamesItsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.go")
	if err := os.WriteFile(path, []byte("package p\n\nfunc f(\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := rewriteArgs([]string{"-outfilelist", filepath.Join(t.TempDir(), "list"), path})
	if err == nil || !strings.HasPrefix(err.Error(), path+":") {
		t.Errorf("got %v, want an error at %s", err, path)
	}
}

func TestAPartlyPlainProfileIsRefused(t *testing.T) {
	root, profile := module(t)

	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	// Leaves q.go without its helpers.
	kept := slices.DeleteFunc(slices.Collect(strings.Lines(string(data))), func(line string) bool {
		_, position, _ := strings.Cut(line, "q.go:")

		return strings.HasPrefix(position, "8.") || strings.HasPrefix(position, "9.") || strings.HasPrefix(position, "10.")
	})
	if err := os.WriteFile(profile, []byte(strings.Join(kept, "")), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := strip(root, []string{profile}); err == nil || !strings.Contains(err.Error(), "q/q.go") {
		t.Errorf("got %v, want an error naming q/q.go", err)
	}
}

func TestPercentagesAreRoundedDown(t *testing.T) {
	for _, c := range []struct {
		covered, total int
		want           float64
	}{{4948, 6600, 74.9}, {392, 500, 78.4}, {3, 3, 100}, {0, 0, 0}} {
		if got := roundDown(&summary{Covered: c.covered, Total: c.total}); got != c.want {
			t.Errorf("%d/%d: got %v, want %v", c.covered, c.total, got, c.want)
		}
	}
}

func TestHelpAndAMissingProfile(t *testing.T) {
	var out bytes.Buffer
	if err := report(".", []string{"-h"}, &out); err != nil || !strings.Contains(out.String(), "-threshold") {
		t.Errorf("-h: got %v and %q", err, &out)
	}

	if err := report(".", nil, &out); err == nil || !strings.Contains(err.Error(), "--profile") {
		t.Errorf("without a profile: got %v", err)
	}
}

func TestAFailedStripChangesNothing(t *testing.T) {
	root, profile := module(t)

	before, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	if err := strip(root, []string{profile, filepath.Join(root, "missing")}); err == nil {
		t.Error("a missing profile was stripped")
	}

	after, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(before, after) {
		t.Error("the first profile was stripped though the second couldn't be")
	}
}

func TestAKilledToolIsReported(t *testing.T) {
	err := runTool(t.Context(), io.Discard, "sh", []string{"-c", "kill -KILL $$"})
	if _, silent := errors.AsType[exitError](err); silent || err == nil || !strings.Contains(err.Error(), "killed") {
		t.Errorf("got %v, want an error that says the tool was killed", err)
	}
}

func TestAnotherLineDirectiveFails(t *testing.T) {
	dir := t.TempDir()
	list, out := filepath.Join(dir, "list"), filepath.Join(dir, "p.cover.go")

	for path, content := range map[string]string{list: out + "\n", out: "//line copy/p.go:1\npackage p\n"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := finish([]string{"-outfilelist", list}, map[string]string{"copy/p.go": "p.go"}); err == nil {
		t.Error("a file that wasn't completed went unnoticed")
	}
}

func TestUnsafeUnderAnotherName(t *testing.T) {
	for _, c := range []struct{ name, function string }{
		{"", "unsafe.Sizeof"}, {"u ", "u.Alignof"}, {". ", "Sizeof"}, {"_ \"unsafe\"; import ", "unsafe.Sizeof"},
	} {
		source := fmt.Sprintf("package p\n\nimport %s\"unsafe\"\n\nfunc f(a, b bool) uintptr { return %s(a && b) }\n", c.name, c.function)

		result, err := rewrite("p.go", []byte(source))
		if err != nil {
			t.Fatal(err)
		}

		if len(result.branches) != 2 || result.branches[0].helper >= 0 || result.branches[1].helper >= 0 {
			t.Errorf("%s: got %+v, want two conditions not measured", c.function, result.branches)
		}
	}
}

func TestALineDirectiveIsRefused(t *testing.T) {
	for _, directive := range []string{"//line other.y:100\n", "/*line other.y:100:1*/"} {
		if _, err := rewrite("p.go", []byte("package p\n\nfunc f() {\n"+directive+"}\n")); err == nil || !strings.Contains(err.Error(), "p.go:4") {
			t.Errorf("%q: got %v, want an error at p.go:4", directive, err)
		}
	}
}

func TestTheStampIsOfMostOfTheHash(t *testing.T) {
	seen := map[[2]int]int{}

	for i := range 3000 {
		result, err := rewrite("p.go", fmt.Appendf(nil, "package p\n\nfunc f(a int) bool { return a == %d && true }\n", i))
		if err != nil {
			t.Fatal(err)
		}

		if other, ok := seen[result.stamp]; ok {
			t.Fatalf("the sources with %d and %d have the same stamp", other, i)
		}

		seen[result.stamp] = i
	}
}

func TestOneLine(t *testing.T) {
	for source, want := range map[string]string{
		`s == "a  b"`: `s == "a  b"`,
		"eq(s, func() bool { // Only then.\n\treturn b\n})": "eq(s, func() bool { return b })",
		"struct {\n\ta int // First.\n\tb, c int\n}":        "struct { a int; b, c int }",
		"x.f(\n\ta,\n\tb,\n)":                               "x.f( a, b, )",
		"struct{ a int `*/` }":                              `struct{ a int "*\x2f" }`,
		"a /* b */ + c":                                     "a + c",
	} {
		if got := oneLine(source); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}
}

func TestACommentLikeALineDirectiveIsAccepted(t *testing.T) {
	for _, comment := range []string{"//line up the values below\n", "/*line up*/\n", "\t//line other.y:100\n"} {
		if _, err := rewrite("p.go", []byte("package p\n\nfunc f() {\n"+comment+"}\n")); err != nil {
			t.Errorf("%q: %v", comment, err)
		}
	}
}

func TestTheAddedCodeNamesNothingPredeclared(t *testing.T) {
	source := `package p

func f(v interface{}, a bool) {
	switch v {
	case 1, 2:
	}

	switch v.(type) {
	case error, fmt.Stringer:
	}

	switch {
	case a && a:
	}

	for range v {
	}
}
`

	result, err := rewrite("p.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}

	added := finishMarkers(string(result.source))
	for _, name := range []string{"int", "any", "true", "false", "nil"} {
		if regexp.MustCompile(`\b` + name + `\b`).MatchString(added) {
			t.Errorf("%s is named in\n%s", name, added)
		}
	}
}
