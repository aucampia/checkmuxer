package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"maps"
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

// plans prepares the module at dir, and returns its plan and the file it is in.
func plans(t *testing.T, dir string) (*plan, string) {
	t.Helper()

	p, err := prepare(t.Context(), dir, nil, []string{"./..."})
	if err != nil {
		t.Fatal(err)
	}

	return p, writePlan(t, p)
}

func writePlan(t *testing.T, p *plan) string {
	t.Helper()

	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}

	planPath := filepath.Join(t.TempDir(), "the plan.json")
	writeFile(t, planPath, string(data))

	return planPath
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runModule runs a module's tests under real go test and cover, with extra
// arguments, and returns the profile they wrote.
func runModule(t *testing.T, dir string, args ...string) string {
	t.Helper()

	data := t.TempDir()
	profile := filepath.Join(t.TempDir(), "cover.out")

	command(t, dir, "go", slices.Concat(
		[]string{"test", "-count=1", "-cover", "-covermode=atomic"}, args, []string{".", "-args", "-test.gocoverdir=" + data})...)
	command(t, dir, "go", "tool", "covdata", "textfmt", "-i="+data, "-o="+profile)

	return profile
}

func toolExecFlag(tool, planPath string) string {
	return fmt.Sprintf("-toolexec='%s' toolexec '--plan=%s'", tool, planPath)
}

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
	p, planPath := plans(t, fixture)

	branches, err := measure(p, runModule(t, fixture, toolExecFlag(buildTool(t), planPath)), nil)
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for _, b := range branches {
		if b.file != "fixture.go" || b.unmeasured {
			t.Errorf("unexpected branch: %+v", b)
		}

		got = append(got, fmt.Sprintf("%d: %s=%d", b.line, b.kind, b.count))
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

	p, planPath := plans(t, dir)

	stripped, plain := runModule(t, dir, toolExecFlag(buildTool(t), planPath)), runModule(t, dir)
	if err := strip(p, []string{stripped}); err != nil {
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
	p, _ := plans(t, fixture)

	profile := runModule(t, fixture)
	if _, err := measure(p, profile, nil); !errors.Is(err, errPlain) {
		t.Errorf("measuring a build without toolexec: %v", err)
	}

	before := sortedLines(t, profile)
	if err := strip(p, []string{profile}); err != nil {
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

	got, _, err := rewriteArgs(&plan{}, args)
	if err != nil || !slices.Equal(got, args) {
		t.Errorf("got %q, %v; want %q", got, err, args)
	}
}

func TestToolFailureKeepsItsExitCode(t *testing.T) {
	err := toolexec(t.Context(), []string{"sh", "-c", "exit 3"}, io.Discard)
	if exit, ok := errors.AsType[exitError](err); !ok || exit.code != 3 {
		t.Errorf("got %v, want exit status 3", err)
	}
}

// module writes a module whose two packages have an if that was only true, and
// returns its plan, a profile of it and a config that excludes the second.
func module(t *testing.T) (p *plan, profile, config string) {
	t.Helper()

	root := t.TempDir()
	source := "package p\n\nfunc f(a bool) {\n\tif a {\n\t\treturn\n\t}\n}\n"

	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/m // Deprecated: a comment is allowed.\n")
	writeFile(t, filepath.Join(root, "p", "p.go"), source)
	writeFile(t, filepath.Join(root, "q", "q.go"), source)

	p, _ = plans(t, root)
	blocks := "mode: atomic\n"

	for _, name := range []string{"example.com/m/p/p.go", "example.com/m/q/q.go"} {
		// The if's block, as wide as the wrapped condition makes it, its
		// body's, and the helpers' for true and false and the stamp.
		stamp := p.Files[name].Stamp
		blocks += strings.ReplaceAll(fmt.Sprintf(
			"F:4.2,4.90 1 2\nF:5.3,5.9 1 2\nF:8.1,8.2 1 2\nF:9.1,9.2 1 0\nF:10.%d,10.%d 1 0\n", stamp[0], stamp[1]), "F", name)
	}

	profile, config = filepath.Join(root, "profile"), filepath.Join(root, "config.yml")
	writeFile(t, profile, blocks)
	writeFile(t, config, "threshold:\n  total: 80\nexclude:\n  paths:\n    - ^q/\n")

	return p, profile, config
}

func TestReport(t *testing.T) {
	p, profile, config := module(t)
	planPath, summaryPath := writePlan(t, p), filepath.Join(t.TempDir(), "summary.json")
	args := []string{"--plan", planPath, "--profile", profile, "--config"}

	var out bytes.Buffer
	if err := report(append(args, config, "--threshold", "50", "--summary-json", summaryPath), &out); err != nil {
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

	if err := report(append(args, config, "--threshold", "50.1"), &out); err == nil {
		t.Error("passed below the threshold")
	}

	if err := report(append(args, config, "extra", "--threshold", "99"), &out); err == nil {
		t.Error("the threshold after an unexpected argument was ignored")
	}

	if err := report(append(args, filepath.Join(t.TempDir(), "none.yml")), &out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a config that isn't there: %v", err)
	}
}

func TestAnEmptyProfileFails(t *testing.T) {
	p, _, _ := module(t)

	empty := filepath.Join(t.TempDir(), "empty")
	writeFile(t, empty, "mode: atomic\n")

	var out bytes.Buffer
	if err := report([]string{"--plan", writePlan(t, p), "--profile", empty}, &out); err == nil {
		t.Error("a profile with no branches passed")
	}

	if want := "Total branch coverage: 0.0% (0/0)\n"; out.String() != want {
		t.Errorf("got %q, want %q", &out, want)
	}
}

func TestASetProfileIsRefused(t *testing.T) {
	p, profile, _ := module(t)

	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	writeFile(t, profile, strings.Replace(string(data), "mode: atomic", "mode: set", 1))

	if _, err := measure(p, profile, nil); err == nil {
		t.Error("a profile of mode set was measured")
	}
}

func TestAProfileOfAnotherPlanIsRefused(t *testing.T) {
	p, profile, _ := module(t)
	p.Files["example.com/m/p/p.go"].Stamp[1]++

	if _, err := measure(p, profile, nil); err == nil || errors.Is(err, errPlain) {
		t.Errorf("got %v, want an error about the plan", err)
	}
}

func TestAFileThatIsNotInThePlanIsListed(t *testing.T) {
	p, profile, _ := module(t)

	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	unknown := "example.com/m/p/p.y:1.1,2.2 1 1\n"
	writeFile(t, profile, string(data)+unknown)

	branches, err := measure(p, profile, nil)
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(branches, branch{file: "p/p.y", line: 1, kind: "file", unmeasured: true}) {
		t.Errorf("p.y isn't listed: %+v", branches)
	}

	if err := strip(p, []string{profile}); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(sortedLines(t, profile), unknown) {
		t.Error("stripping the profile lost p.y")
	}
}

// TestToolexecRefusesWhatWasNotPrepared has a source that changed or that
// prepare didn't see fail the build, rather than go uncounted.
func TestToolexecRefusesWhatWasNotPrepared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.go")
	writeFile(t, path, "package p\n")

	args := []string{"-outfilelist", filepath.Join(t.TempDir(), "list"), path}

	for _, p := range []*plan{{}, {Files: map[string]*filePlan{"p.go": {Path: path, Hash: hash(nil)}}}} {
		if _, _, err := rewriteArgs(p, args); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("got %v, want an error naming %s", err, path)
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

func TestAMissedBranchIsOneLine(t *testing.T) {
	var out bytes.Buffer

	writeReport(&out, []branch{{file: "a.go", line: 3, kind: "cond-true", detail: "f(func() bool {\n\t\treturn x\n\t})"}})

	if want := "a.go:3: cond-true (f(func() bool { return x })) never taken\n"; !strings.HasPrefix(out.String(), want) {
		t.Errorf("got %q, want it to start with %q", &out, want)
	}
}

// TestErrorsInTheSourceNameTheirFile has an error of the source, or of its types,
// fail prepare.
func TestErrorsInTheSourceNameTheirFile(t *testing.T) {
	for _, source := range []string{"package p\n\nfunc f(\n", "package p\n\nvar x int = true\n"} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "go.mod"), "module m\n")
		writeFile(t, filepath.Join(dir, "p.go"), source)

		if _, err := prepare(t.Context(), dir, nil, []string{"."}); err == nil || !strings.Contains(err.Error(), "p.go:3") {
			t.Errorf("%q: got %v, want an error at p.go:3", source, err)
		}
	}
}

func TestAFileThatUsesCgoIsRefused(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CGO_ENABLED", "1")
	writeFile(t, filepath.Join(dir, "go.mod"), "module m\n")
	writeFile(t, filepath.Join(dir, "p.go"), "package p\n")
	writeFile(t, filepath.Join(dir, "c.go"), "package p\n\nimport \"C\"\n")

	_, err := prepare(t.Context(), dir, nil, []string{"."})
	if err == nil || !strings.Contains(err.Error(), "c.go: uses cgo") || strings.Contains(err.Error(), "p.go") {
		t.Errorf("got %v, want an error that c.go uses cgo", err)
	}
}

func TestPrepareReadsTheBuildFlags(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module m\n")
	writeFile(t, filepath.Join(dir, "p.go"), "package p\n")
	writeFile(t, filepath.Join(dir, "tagged.go"), "//go:build tagged\n\npackage p\n")
	t.Chdir(dir)

	planPath := filepath.Join(dir, "plan.json")
	if err := run(t.Context(), []string{"prepare", "--plan", planPath, "--build-flag=-tags=tagged", "."}, io.Discard); err != nil {
		t.Fatal(err)
	}

	p, err := readPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := slices.Sorted(maps.Keys(p.Files)), []string{"m/p.go", "m/tagged.go"}; !slices.Equal(got, want) || p.Module != "m" {
		t.Errorf("got %q of module %q, want %q", got, p.Module, want)
	}
}

func TestAPartlyPlainProfileIsRefused(t *testing.T) {
	p, profile, _ := module(t)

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

	if err := strip(p, []string{profile}); err == nil || !strings.Contains(err.Error(), "q/q.go") {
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

func TestHelpAndMissingFlags(t *testing.T) {
	for _, command := range []string{"", "prepare", "strip", "toolexec"} {
		args := strings.Fields(command)
		if err := run(t.Context(), append(args, "-h"), io.Discard); err != nil {
			t.Errorf("%s -h: %v", command, err)
		}
	}

	for want, args := range map[string][]string{
		"--profile": {}, "--plan": {"--profile", "x"}, "--plan is": {"prepare", "."}, "--plan is required": {"strip", "x"}, "no profile": {"strip"}, "no tool": {"toolexec"},
	} {
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q in it", args, err, want)
		}
	}
}

func TestAFailedStripChangesNothing(t *testing.T) {
	p, profile, _ := module(t)

	before, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}

	if err := strip(p, []string{profile, filepath.Join(t.TempDir(), "missing")}); err == nil {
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

// planSource plans a file of source, which can import only unsafe.
func planSource(t *testing.T, source string) (*filePlan, error) {
	t.Helper()

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "p.go", source, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	info := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Defs:  map[*ast.Ident]types.Object{},
		Uses:  map[*ast.Ident]types.Object{},
	}
	if _, err := (&types.Config{Importer: importer.Default()}).Check("p", fset, []*ast.File{file}, info); err != nil {
		t.Fatal(err)
	}

	return planFile(fset, file, []byte(source), info)
}

func TestUnsafeUnderAnotherName(t *testing.T) {
	for _, c := range []struct{ name, function string }{
		{"", "unsafe.Sizeof"}, {"u ", "u.Alignof"}, {". ", "Sizeof"}, {"_ \"unsafe\"; import ", "unsafe.Sizeof"},
	} {
		planned, err := planSource(t, fmt.Sprintf(
			"package p\n\nimport %s\"unsafe\"\n\nfunc f(a, b bool) uintptr { return %s(a && b) }\n", c.name, c.function))
		if err != nil {
			t.Fatal(err)
		}

		if len(planned.Branches) != 0 {
			t.Errorf("%s: got %+v, want no branches", c.function, planned.Branches)
		}
	}
}

func TestALineDirectiveIsRefused(t *testing.T) {
	for _, directive := range []string{"//line other.y:100\n", "/*line other.y:100:1*/"} {
		if _, err := planSource(t, "package p\n\nfunc f() {\n"+directive+"}\n"); err == nil || !strings.Contains(err.Error(), "p.go:4") {
			t.Errorf("%q: got %v, want an error at p.go:4", directive, err)
		}

		// Unless it is a generator's.
		if _, err := planSource(t, "// Code generated by x. DO NOT EDIT.\n\npackage p\n\nfunc f() {\n"+directive+"}\n"); err != nil {
			t.Errorf("%q, generated: %v", directive, err)
		}
	}
}

func TestTheStampTellsSourcesApart(t *testing.T) {
	seen := map[[2]int]int{}

	for i := range 3000 {
		planned, err := planSource(t, fmt.Sprintf("package p\n\nfunc f(a int, b bool) bool { return a == %d && b }\n", i))
		if err != nil {
			t.Fatal(err)
		}

		if other, ok := seen[planned.Stamp]; ok {
			t.Fatalf("the sources with %d and %d have the same stamp", other, i)
		}

		seen[planned.Stamp] = i
	}
}

func TestOneLine(t *testing.T) {
	for source, want := range map[string]string{
		`s == "a  b"`: `s == "a  b"`,
		"eq(s, func() bool { // Only then.\n\treturn b\n})": "eq(s, func() bool { return b })",
		"struct {\n\ta int // First.\n\tb, c int\n}":        "struct { a int; b, c int }",
		"x.f(\n\ta,\n\tb,\n)":                               "x.f( a, b, )",
		"struct{ a int `*/` }":                              `struct{ a int "*\x2f" }`,
		"eq(s, `a\nb`)":                                     `eq(s, "a\nb")`,
		"func() bool { a(); return b }":                     "func() bool { a(); return b }",
		"func() {\n\tvar (\n\t\ta int\n\t)\n}":              "func() { var ( a int ) }",
		"a /* b */ + c":                                     "a + c",
	} {
		if got := oneLine(source); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}
}

func TestACommentLikeALineDirectiveIsAccepted(t *testing.T) {
	for _, comment := range []string{"//line up the values below\n", "/*line up*/\n", "\t//line other.y:100\n"} {
		if _, err := planSource(t, "package p\n\nfunc f() {\n"+comment+"}\n"); err != nil {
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
	case error, interface{ F() }:
	}

	switch {
	case a && a:
	}

	for a {
	}
}
`

	planned, err := planSource(t, source)
	if err != nil {
		t.Fatal(err)
	}

	added := finishMarkers(string(planned.Rewritten))
	for _, name := range []string{"int", "any", "true", "false", "nil"} {
		if regexp.MustCompile(`\b` + name + `\b`).MatchString(added) {
			t.Errorf("%s is named in\n%s", name, added)
		}
	}
}
