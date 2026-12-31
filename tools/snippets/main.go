// Command snippets fills the code blocks of Markdown pages from regions of
// other files, or checks that they are filled, so a page shows code that is
// there, such as that of a doc example or of the demo project.
//
// A page names a region, or a whole file, by a path relative to the page:
//
//	<!-- snippet: go-task/code/Taskfile.yml#docs-tee -->
//	<!-- endSnippet -->
//
// and the file marks the region with comment lines:
//
//	# begin-snippet: docs-tee
//	...
//	# end-snippet
//
// Usage:
//
//	go run ./tools/snippets [-check] [-root DIR] FILE...
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("snippets", flag.ContinueOnError)
	flags.SetOutput(stderr)
	check := flags.Bool("check", false, "report stale pages and write nothing")
	root := flags.String("root", ".", "the directory no page or snippet file may be outside")

	if err := flags.Parse(args); err != nil {
		return 2
	}

	if flags.NArg() == 0 {
		fmt.Fprintln(stderr, "snippets: no Markdown files given")

		return 2
	}

	e, err := newEmbedder(*root)
	if err != nil {
		fmt.Fprintf(stderr, "snippets: %v\n", err)

		return 2
	}
	defer e.root.Close()

	var counts tally

	for _, page := range flags.Args() {
		result, err := e.page(page, *check)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)

			counts.errors++

			continue
		}

		counts.report(stdout, result, *check)
	}

	counts.summary(stdout, *check)

	if counts.errors > 0 || counts.stale > 0 {
		return 1
	}

	return 0
}

// tally counts the snippets of every page, by what was found.
type tally struct {
	pages, fresh, stale, updated, errors int
}

// report prints a line for each snippet of a page, with what it was found
// to be, and for a stale one under -check what its block has and what its
// region gives.
func (t *tally) report(w io.Writer, result pageResult, check bool) {
	if len(result.snippets) > 0 {
		t.pages++
	}

	for _, s := range result.snippets {
		state := "ok"

		switch {
		case s.fresh():
			t.fresh++
		case check:
			state = "stale, run task snippets:fix"
			t.stale++
		default:
			state = "updated"
			t.updated++
		}

		fmt.Fprintf(w, "%s:%d: %s: %s\n", result.page, s.line, s.ref, state)

		if check && !s.fresh() {
			for _, l := range s.current {
				fmt.Fprintf(w, "  - %s\n", l)
			}

			for _, l := range s.want {
				fmt.Fprintf(w, "  + %s\n", l)
			}
		}
	}
}

func (t *tally) summary(w io.Writer, check bool) {
	changed := fmt.Sprintf("%d updated", t.updated)
	if check {
		changed = fmt.Sprintf("%d stale", t.stale)
	}

	fmt.Fprintf(w, "snippets: %d in %d pages: %d ok, %s, %d pages with errors\n",
		t.fresh+t.stale+t.updated, t.pages, t.fresh, changed, t.errors)
}
