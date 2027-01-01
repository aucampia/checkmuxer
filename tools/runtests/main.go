// Command runtests runs chosen tests with go test, as task test runs them but
// without coverage. It fails unless a test that matches -run passes, which go
// test doesn't: it succeeds when nothing matches, and when only a subtest
// pattern's parent does.
//
// Usage:
//
//	go run ./tools/runtests [-packages PACKAGES] [-run REGEXP] [-count N] [-failfast] [-parallel N]
//
// The environment variables TEST_PACKAGES, TEST_RUN, TEST_COUNT,
// TEST_FAILFAST and TEST_PARALLEL give the defaults of the flags.
package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// goTimeout is for each package, all repeats together. It ends a hang with its
// stacks.
const goTimeout = "20m"

const noTestPassed = "no test passed: there was none to run, -run matched none, or all were skipped"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

type options struct {
	packages string
	run      string
	count    int
	failfast bool
	parallel int
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}

	if err != nil {
		fmt.Fprintf(stderr, "runtests: %v\n", err)

		return 2
	}

	wanted, err := parsePattern(opts.run)
	if err != nil {
		fmt.Fprintf(stderr, "runtests: -run: %v\n", err)

		return 2
	}

	return goTest(ctx, goTestArgs(opts), wanted, stdout, stderr)
}

func parseOptions(args []string, stderr io.Writer) (options, error) {
	count, err := strconv.Atoi(cmp.Or(os.Getenv("TEST_COUNT"), "1"))
	if err != nil {
		return options{}, fmt.Errorf("TEST_COUNT: %w", err)
	}

	failfast, err := strconv.ParseBool(cmp.Or(os.Getenv("TEST_FAILFAST"), "false"))
	if err != nil {
		return options{}, fmt.Errorf("TEST_FAILFAST: %w", err)
	}

	parallel, err := strconv.Atoi(cmp.Or(os.Getenv("TEST_PARALLEL"), strconv.Itoa(defaultParallel())))
	if err != nil {
		return options{}, fmt.Errorf("TEST_PARALLEL: %w", err)
	}

	var opts options

	flags := flag.NewFlagSet("runtests", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&opts.packages, "packages", os.Getenv("TEST_PACKAGES"),
		"packages, separated by spaces or newlines; all when empty")
	flags.StringVar(&opts.run, "run", os.Getenv("TEST_RUN"),
		"go test's -run: the tests and subtests to run; all when empty")
	flags.IntVar(&opts.count, "count", count, "go test's -count: how many times to run each test")
	flags.BoolVar(&opts.failfast, "failfast", failfast, "stop a package's tests at its first failure")

	flags.IntVar(&opts.parallel, "parallel", parallel,
		"go test's -parallel: how many tests of a package run at once")

	if err := flags.Parse(args); err != nil {
		return options{}, err
	}

	if flags.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q: packages go in -packages", flags.Arg(0))
	}

	if opts.count < 1 {
		return options{}, fmt.Errorf("-count has to be at least 1, not %d", opts.count)
	}

	return opts, nil
}

// defaultParallel is as TEST_PARALLEL in Taskfile.yml.
func defaultParallel() int {
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		return runtime.NumCPU() * 4
	}

	return max(1, runtime.NumCPU()/2)
}

func goTestArgs(opts options) []string {
	packages := strings.Fields(opts.packages)
	if len(packages) == 0 {
		packages = []string{"./..."}
	}

	return append([]string{
		"test",
		"-json",
		"-race",
		"-shuffle=on",
		"-timeout=" + goTimeout,
		"-parallel=" + strconv.Itoa(opts.parallel),
		"-count=" + strconv.Itoa(opts.count),
		"-failfast=" + strconv.FormatBool(opts.failfast),
		"-run=" + opts.run,
	}, packages...)
}

// pattern is go test's -run: alternatives of one regexp for each level of a
// test's name.
type pattern [][]*regexp.Regexp

// parsePattern splits a -run value as testing's splitRegexp does: on | and /
// outside brackets and parentheses, with whitespace read as _, as in test
// names.
func parsePattern(value string) (pattern, error) {
	var (
		wanted           pattern
		levels           []*regexp.Regexp
		element          strings.Builder
		brackets, parens int
		escaped          bool
	)

	endElement := func() error {
		level, err := regexp.Compile(element.String())
		if err != nil {
			return err
		}

		levels = append(levels, level)

		element.Reset()

		return nil
	}

	for _, r := range value {
		split := false

		switch {
		case escaped:
			escaped = false
		case r == '\\':
			escaped = true
		case r == '[':
			brackets++
		case r == ']':
			brackets = max(0, brackets-1)
		case r == '(' && brackets == 0:
			parens++
		case r == ')' && brackets == 0:
			parens--
		case (r == '/' || r == '|') && brackets == 0 && parens == 0:
			split = true
		}

		if !split {
			if unicode.IsSpace(r) {
				r = '_'
			}

			element.WriteRune(r)

			continue
		}

		if err := endElement(); err != nil {
			return nil, err
		}

		if r == '|' {
			wanted, levels = append(wanted, levels), nil
		}
	}

	if err := endElement(); err != nil {
		return nil, err
	}

	return append(wanted, levels), nil
}

// matches says whether a test's name matches every level of an alternative.
func (p pattern) matches(name string) bool {
	names := strings.Split(name, "/")

	return slices.ContainsFunc(p, func(levels []*regexp.Regexp) bool {
		if len(names) < len(levels) {
			return false
		}

		for i, level := range levels {
			if !level.MatchString(names[i]) {
				return false
			}
		}

		return true
	})
}

// event is a line of go test -json, as go doc test2json describes it.
type event struct {
	Action string `json:"Action"`
	Test   string `json:"Test"`
	Output string `json:"Output"`
}

// copyOutput passes the output in go test -json's events on, and says whether
// a test that matches wanted passed. Its events tell a test's result apart from
// what the test printed, which the text of go test -v doesn't.
func copyOutput(w io.Writer, r io.Reader, wanted pattern) (bool, error) {
	passed := false
	lines := bufio.NewReader(r)

	for {
		// Not a Scanner, which gives up on a long line.
		line, err := lines.ReadString('\n')

		var e event
		if json.Unmarshal([]byte(line), &e) != nil {
			// Not an event, so shown as it is.
			e = event{Output: line}
		}

		if e.Action == "pass" && e.Test != "" && wanted.matches(e.Test) {
			passed = true
		}

		if _, writeErr := io.WriteString(w, e.Output); writeErr != nil {
			return passed, writeErr
		}

		if errors.Is(err, io.EOF) {
			return passed, nil
		}

		if err != nil {
			return passed, err
		}
	}
}

// goTest runs go with args, and gives the exit status.
func goTest(ctx context.Context, args []string, wanted pattern, stdout, stderr io.Writer) int {
	fmt.Fprintf(stderr, "runtests: go %q\n", args)

	// The packages and the pattern are the caller's to choose, and no shell
	// reads them.
	cmd := exec.CommandContext(ctx, "go", args...)
	// Task sets it, and the tests must not take it for that of the commands
	// they run.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "CHECKMUXER_NAME=")
	})
	cmd.Stderr = stderr

	output, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}

	if err != nil {
		fmt.Fprintf(stderr, "runtests: %v\n", err)

		return 1
	}

	passed, copyErr := copyOutput(stdout, output, wanted)
	if copyErr != nil {
		// Read on, so go test isn't left blocked writing.
		_, drainErr := io.Copy(io.Discard, output)
		copyErr = errors.Join(copyErr, drainErr)
	}

	var exit *exec.ExitError

	switch err := cmd.Wait(); {
	case errors.As(err, &exit):
		return max(1, exit.ExitCode())
	case cmp.Or(err, copyErr) != nil:
		fmt.Fprintf(stderr, "runtests: %v\n", cmp.Or(err, copyErr))

		return 1
	case passed:
		return 0
	}

	if os.Getenv("GITHUB_ACTIONS") == "true" {
		fmt.Fprintf(stdout, "::error::%s\n", noTestPassed)
	} else {
		fmt.Fprintf(stderr, "runtests: %s\n", noTestPassed)
	}

	return 1
}
