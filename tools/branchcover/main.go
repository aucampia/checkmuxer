// Command branchcover measures branch coverage from Go coverage profiles of a
// build made with its toolexec mode:
//
//	go test -toolexec '<branchcover> toolexec' -covermode=atomic ...
//	branchcover strip cover.out   # back to the profile of a plain build
//	branchcover --profile merged.out --config .testcoverage.yml --threshold 70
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
//     run, and for it having ended without. A for without a condition can't be
//     skipped, nor can a range over a literal that isn't empty.
//
// What already says which way a statement went isn't counted twice: an if or for
// of a single condition, negated or not, has no if or loop-entered branches, and
// a clause whose values or types are counted has no case branch, unless a fallthrough
// enters it. That none of a tagless switch's cases matched is its last value
// being false.
//
// A branch that nothing in the profile counts is listed as not measured, and left
// out of the total: the operands of &&, || and ! in the argument of len or cap,
// or in what a range is over, when Go might take only the length of an array
// there, and not evaluate it, and those in unsafe.Sizeof and the like. Counting them could have it evaluated. The source
// alone, without types, can't always tell. So are the types of a type switch's
// case that name what the switch's variable shadows.
//
// The toolexec mode adds what counts these to the source as it goes to
// cmd/cover, in a copy in the build's temporary directory, so the sources are
// never changed: calls of helper functions appended to the file, which cover
// counts as it does any other. What cover would count as statements it adds
// after cover has run.
//
// Limits:
//
//   - A case-value is told from how often the values before and after it were
//     compared, so one whose comparison panics looks matched.
//   - A file with a line directive, as some generators write, fails the build.
//   - A loop that always runs for another reason, such as one over a named
//     constant, is listed as never skipped.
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
			return toolexec(ctx, args[1:])
		case "strip":
			return strip(".", args[1:])
		}
	}

	return report(".", args, out)
}

type summary struct {
	Covered int     `json:"covered"`
	Total   int     `json:"total"`
	Percent float64 `json:"percent"`
}

func report(root string, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("branchcover", flag.ContinueOnError)
	profile := flags.String("profile", "", "the coverage profile to read, of a build made with toolexec")
	config := flags.String("config", "", "go-test-coverage's config, whose exclude.paths are left out")
	threshold := flags.Float64("threshold", 0, "the lowest branch coverage, in percent, that passes")
	summaryPath := flags.String("summary-json", "", "a file to write the total to, as JSON")

	// The caller prints the error.
	flags.SetOutput(io.Discard)

	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		flags.SetOutput(out)
		flags.Usage()

		return nil
	} else if err != nil {
		return err
	}

	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	if *profile == "" {
		return errors.New("--profile is required")
	}

	excluded, err := readExclusions(*config)
	if err != nil {
		return err
	}

	branches, err := measure(root, *profile, excluded)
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
