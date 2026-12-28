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
//   - case, implicit-default: each switch, type switch and select clause, and
//     for a switch without a default, matching none of its cases.
//   - loop-entered: each for and range body.
//   - cond-true, cond-false: each operand of &&, || and !, and each if, for
//     and tagless case condition that is none of those.
//
// An if, for or tagless case of a single condition, negated or not, has only
// its cond branches, which already say which way it went, and a switch whose
// last case is one has no implicit-default. A case that a fallthrough enters has
// its case branch too, as it can be entered without its condition.
//
// A branch that no block of the profile gives a count for is listed as not
// measured, and left out of the total.
//
// The toolexec mode wraps each such condition as it goes to cmd/cover, in a
// copy in the build's temporary directory, so the sources are never changed:
// cover then counts how often each was true and false, in two helper
// functions per condition appended to the file.
//
// Limits:
//
//   - A case of several values is measured as one clause, not per value.
//   - Of a loop, only whether its body ran is measured, not whether it was
//     skipped.
//   - A block is counted as it is entered, so when a statement panics or
//     exits, an if-false or implicit-default after it in the same block can
//     look taken. The cond branches are counted directly.
//   - An operand of &&, || or ! in the argument of len or cap, or in what a
//     range is over, isn't counted, as wrapping it could have Go evaluate an
//     array it otherwise only takes the length of.
//   - A run killed before it exits loses its counts, so its branches can
//     look missed.
//   - A file built into nothing the tests ran, such as another system's, isn't
//     in the profile, so its branches aren't counted at all.
//   - A switch with a fallthrough has no implicit-default branch, and that of
//     one a goto jumps to is not measured.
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

	if err := flags.Parse(args); err != nil {
		return err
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
		return fmt.Errorf("branch coverage %.1f%% is below the threshold of %g%%", total.Percent, *threshold)
	}

	return nil
}
