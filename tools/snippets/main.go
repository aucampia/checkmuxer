// Command snippets fills the code blocks of Markdown pages from regions of
// the files beside them, or checks that they are filled, so a page shows
// only code that a doc example runs.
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

	failed := false

	for _, page := range flags.Args() {
		result, err := e.page(page, *check)
		if err != nil {
			fmt.Fprintf(stderr, "%v\n", err)

			failed = true

			continue
		}

		for _, stale := range result.stale {
			fmt.Fprint(stderr, stale)

			failed = true
		}

		if result.written {
			fmt.Fprintf(stdout, "snippets: updated %s\n", page)
		}
	}

	if failed {
		return 1
	}

	return 0
}
