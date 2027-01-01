package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPatternMatches(t *testing.T) {
	for _, tt := range []struct {
		run, name string
		want      bool
	}{
		{"", "TestA", true},
		{"A", "TestA", true},
		{"TestB", "TestA", false},
		{"TestA/sub", "TestA/sub", true},
		{"TestA/nosuch", "TestA", false},
		{"TestA/nosuch|TestNoSuch", "TestA", false},
		{"TestA/nosuch|TestB", "TestB", true},
		{"Test(A|B)", "TestB", true},
		{"TestA[^(]*/nosuch", "TestA", false},
		{"TestA/[)]|sub", "TestA", false},
		{`TestA\|B`, "TestA|B", true},
		{"TestA/two words", "TestA/two_words", true},
		{"TestA//", "TestA/b", false},
		{"TestA/n.$", "TestA/né", true},
		{`(?U)\QTestA\E`, "TestA", true},
	} {
		wanted, err := parsePattern(tt.run)
		if err != nil {
			t.Fatalf("parsePattern(%q): %v", tt.run, err)
		}

		if got := wanted.matches(tt.name); got != tt.want {
			t.Errorf("%q matches %q: %v, not %v", tt.run, tt.name, got, tt.want)
		}
	}
}

// fakeGo puts a go on PATH that runs script, with go's arguments.
func fakeGo(t *testing.T, script string) {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, name := range []string{"TEST_PACKAGES", "TEST_RUN", "TEST_COUNT", "TEST_FAILFAST", "TEST_PARALLEL", "GITHUB_ACTIONS"} {
		t.Setenv(name, "")
	}
}

func TestRunExitStatus(t *testing.T) {
	const okEvent = `echo '{"Action":"pass","Test":"TestA"}'`

	for _, tt := range []struct {
		script string
		want   int
	}{
		{okEvent + `; echo '{"Action":"output","Output":"ok\\n"}'`, 0},
		{`echo plain; printf '{"Action":"pass","Test":"TestA/sub"}'`, 0},
		{`echo '{"Action":"skip","Test":"TestA"}'; echo plain`, 1},
		// What a test prints isn't its result.
		{`echo '{"Action":"output","Test":"TestA","Output":"--- PASS: TestA\\n"}'`, 1},
		{`echo 'ok  pkg [no tests to run]'; echo '{"Action":"pass","Package":"pkg"}'`, 1},
		{okEvent + "; echo plain; exit 3", 3},
	} {
		fakeGo(t, tt.script)

		var stdout, stderr bytes.Buffer
		if got := run(t.Context(), []string{"-run=TestA"}, &stdout, &stderr); got != tt.want {
			t.Errorf("%s: exit %d, not %d: %s", tt.script, got, tt.want, &stderr)
		}

		if strings.Contains(tt.script, "plain") && !strings.Contains(stdout.String(), "plain") {
			t.Errorf("%s: a line that is no event wasn't passed on: %q", tt.script, &stdout)
		}
	}
}

func TestRunPassesGoTheChosenTests(t *testing.T) {
	fakeGo(t, `printf '%s\n' "$@" "name=${CHECKMUXER_NAME-unset}" '{"Action":"pass","Test":"A"}'`)
	t.Setenv("CHECKMUXER_NAME", "test:chosen")
	t.Setenv("TEST_PACKAGES", "./a\n./b ./c")
	t.Setenv("TEST_RUN", "A|B $x")
	t.Setenv("TEST_COUNT", "2")
	t.Setenv("TEST_FAILFAST", "true")
	t.Setenv("TEST_PARALLEL", "3")

	var stdout, stderr bytes.Buffer
	if got := run(t.Context(), nil, &stdout, &stderr); got != 0 {
		t.Fatalf("exit %d: %s", got, &stderr)
	}

	for _, want := range []string{"\n-parallel=3\n-count=2\n", "\n-failfast=true\n-run=A|B $x\n./a\n./b\n./c\nname=unset\n"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("go got %q, without %q", &stdout, want)
		}
	}
}

func TestRunTestsEveryPackageByDefault(t *testing.T) {
	args := goTestArgs(options{packages: " \n ", count: 1})
	if got := args[len(args)-1]; got != "./..." {
		t.Errorf("the package is %q, not ./...", got)
	}
}

func TestRunRefuses(t *testing.T) {
	for _, args := range [][]string{
		{"-run=("},
		{"-run=(/|a"},
		{"-count=0"},
		{"-nosuch"},
		{"./internal/cli"},
	} {
		fakeGo(t, `echo '{"Action":"pass","Test":"a"}'`)

		var stdout, stderr bytes.Buffer
		if got := run(t.Context(), args, &stdout, &stderr); got != 2 {
			t.Errorf("%v: exit %d, not 2: %s", args, got, &stderr)
		}
	}

	for _, name := range []string{"TEST_COUNT", "TEST_FAILFAST", "TEST_PARALLEL"} {
		fakeGo(t, `echo '{"Action":"pass","Test":"a"}'`)
		t.Setenv(name, "many")

		var stdout, stderr bytes.Buffer
		if got := run(t.Context(), nil, &stdout, &stderr); got != 2 {
			t.Errorf("%s=many: exit %d, not 2: %s", name, got, &stderr)
		}
	}
}

func TestRunAnnotatesInActions(t *testing.T) {
	fakeGo(t, "exit 0")
	t.Setenv("GITHUB_ACTIONS", "true")

	var stdout, stderr bytes.Buffer
	if got := run(t.Context(), nil, &stdout, &stderr); got != 1 {
		t.Fatalf("exit %d: %s", got, &stderr)
	}

	if !strings.HasPrefix(stdout.String(), "::error::") {
		t.Errorf("no annotation: %q", &stdout)
	}
}
