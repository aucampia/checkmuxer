// Command branchcover measures branch coverage from Go coverage profiles of a
// build made with its toolexec mode:
//
//	branchcover prepare --plan plan.json ./...
//	go test -toolexec '<branchcover> toolexec --plan <absolute path>/plan.json' -covermode=atomic ...
//	branchcover strip --plan plan.json cover.out   # back to the profile of a plain build
//	branchcover --plan plan.json --profile merged.out --config .testcoverage.yml --threshold 70
//
// A branch is covered when it was taken at least once:
//
//   - if-true, if-false: each if of several conditions, else if included.
//   - cond-true, cond-false: each operand of &&, || and !, each if, for and
//     tagless case condition that is none of those, and each tagless case value.
//   - case: each switch, type switch and select clause.
//   - case-value: each value of a tagged switch's case of several, or of one
//     that the case before falls through to.
//   - case-type: each type of a type switch's case of several.
//   - implicit-default: for a tagged switch or a type switch without a default,
//     matching none of its cases.
//   - loop-entered, loop-skipped: each for and range loop, for its body having
//     run, and for it having ended without.
//
// What already says which way a statement went isn't counted twice: an if or for
// of a single condition, negated or not, has no if or loop-entered branches, and
// a clause whose values or types are counted has no case branch, unless a
// fallthrough enters it. That none of a tagless switch's cases matched is its
// last value being false.
//
// Nor is what can go only one way a branch: a condition that is a constant, a
// loop over a constant, an array or a literal, which always or never runs, and
// anything in an expression that Go doesn't evaluate, such as the argument of
// unsafe.Sizeof, or an array that it only takes the length of.
//
// prepare type-checks the packages, and writes what is to be added to each file,
// and what counts each branch, to the plan. The toolexec mode gives cmd/cover
// copies of the files with that added, so the sources are never changed: calls of
// helper functions appended to the file, which cover counts as it does any other.
// What cover would count as statements it adds after cover has run.
//
// Limits:
//
//   - A case-value is told from how often the values before and after it were
//     compared, so one whose comparison panics looks matched.
//   - A loop that always runs for a reason that isn't in its range, as in
//     for i := 0; i < 3; i++, is listed as never skipped.
//   - A generated file is left out, and a file that isn't one but has a line
//     directive is refused, as is one that uses cgo.
//   - The added calls can keep a function from being inlined, so that a test of
//     how much it allocates fails.
//   - A run killed before it exits loses its counts, so its branches can
//     look missed.
//   - A file built into nothing the tests ran, such as another system's, isn't
//     in the profile, so its branches aren't counted at all.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		if exit, ok := errors.AsType[exitError](err); ok {
			os.Exit(exit.code)
		}

		fmt.Fprintf(os.Stderr, "branchcover: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "toolexec":
			return toolexec(ctx, args[1:], out)
		case "prepare":
			return prepareCommand(ctx, args[1:], out)
		case "strip":
			return stripCommand(args[1:], out)
		}
	}

	return report(args, out)
}

type summary struct {
	Covered int     `json:"covered"`
	Total   int     `json:"total"`
	Percent float64 `json:"percent"`
}

// parseFlags parses args, and reports whether they asked for help, which it
// writes to out. The caller prints an error.
func parseFlags(flags *flag.FlagSet, args []string, out io.Writer) (done bool, err error) {
	flags.SetOutput(io.Discard)

	err = flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		flags.SetOutput(out)
		flags.Usage()

		return true, nil
	}

	return false, err
}

func report(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("branchcover", flag.ContinueOnError)
	planPath := flags.String("plan", "", "the plan the profile's build used")
	profile := flags.String("profile", "", "the coverage profile to read, of a build made with toolexec")
	config := flags.String("config", "", "go-test-coverage's config, whose exclude.paths are left out")
	threshold := flags.Float64("threshold", 0, "the lowest branch coverage, in percent, that passes")
	summaryPath := flags.String("summary-json", "", "a file to write the total to, as JSON")

	if done, err := parseFlags(flags, args, out); done || err != nil {
		return err
	}

	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if *profile == "" {
		return errors.New("--profile is required")
	}

	p, err := readPlan(*planPath)
	if err != nil {
		return err
	}

	excluded, err := readExclusions(*config)
	if err != nil {
		return err
	}

	branches, err := measure(p, *profile, excluded)
	if err != nil {
		return err
	}

	total := writeReport(out, branches)
	if total.Total == 0 {
		return fmt.Errorf("%s: no branches measured", *profile)
	}

	if *summaryPath != "" {
		data, err := json.Marshal(total)
		if err != nil {
			return err
		}

		if err := atomicfile.WriteFile(*summaryPath, append(data, '\n')); err != nil {
			return err
		}
	}

	if total.Percent < *threshold {
		return fmt.Errorf("branch coverage %.1f%% is below the threshold of %g%%", roundDown(&total), *threshold)
	}

	return nil
}
