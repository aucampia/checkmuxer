package main

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"

	"golang.org/x/tools/cover"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// profileFile is a file of a profile, in the original source's positions.
type profileFile struct {
	// name is the file's as the profile gives it.
	name string
	// plan is nil when prepare knew of no such file.
	plan   *filePlan
	blocks []cover.ProfileBlock
	// helpers are the counts of the plan's helpers.
	helpers map[int]int
}

type profile struct {
	mode  string
	files []*profileFile
}

// errPlain is a file without the helpers' counts.
var errPlain = errors.New("no condition was counted: was it built with branchcover toolexec?")

// readProfile reads the profile at profilePath, of a build by toolexec of p,
// taking the helpers' blocks out of it and giving the others the columns they
// have in the original sources.
func readProfile(p *plan, profilePath string) (*profile, error) {
	parsed, err := cover.ParseProfiles(profilePath)
	if err != nil {
		return nil, err
	}

	result := &profile{mode: "atomic"}
	counted := false

	var plain error

	for _, of := range parsed {
		file, err := readFile(p.Files[of.FileName], of)
		if errors.Is(err, errPlain) {
			plain = cmp.Or(plain, err)

			continue
		}

		if err != nil {
			return nil, err
		}

		counted = counted || len(file.helpers) > 0
		result.mode = of.Mode
		result.files = append(result.files, file)
	}

	// Not errPlain, as the profile isn't one of a plain build.
	if plain != nil && counted {
		return nil, fmt.Errorf("%s: other files were counted, but %s", profilePath, plain.Error())
	}

	return result, plain
}

func readFile(planned *filePlan, of *cover.Profile) (*profileFile, error) {
	file := &profileFile{name: of.FileName, plan: planned, helpers: map[int]int{}}

	if planned == nil || planned.Helpers == 0 {
		file.blocks = of.Blocks

		return file, nil
	}

	stamp := [2]int{}

	for _, b := range of.Blocks {
		if b.StartLine > planned.Lines {
			helper := b.StartLine - planned.Lines - 1

			file.helpers[helper] = b.Count
			if helper == planned.Helpers-1 {
				stamp = [2]int{b.StartCol, b.EndCol}
			}

			continue
		}

		b.StartCol = planned.originalColumn(b.StartLine, b.StartCol)
		b.EndCol = planned.originalColumn(b.EndLine, b.EndCol)
		file.blocks = append(file.blocks, b)
	}

	if len(file.helpers) == 0 {
		return nil, fmt.Errorf("%s: %w", of.FileName, errPlain)
	}

	if len(file.helpers) != planned.Helpers || stamp != planned.Stamp {
		return nil, fmt.Errorf("%s: the profile is of a build with another plan: run branchcover prepare, and the tests, again", of.FileName)
	}

	return file, nil
}

// originalColumn maps a column of the rewritten source back to the original.
func (f *filePlan) originalColumn(line, col int) int {
	added := 0

	for _, ins := range f.Insertions {
		if ins.Line != line {
			continue
		}

		if col < ins.Col+added+ins.Size {
			return min(col-added, ins.Col)
		}

		added += ins.Size
	}

	return col - added
}

// firstIn returns the count of the first block to start in s, where the code
// there is entered. An empty body or clause has a block of no statements.
func (f *profileFile) firstIn(s *span) (int, bool) {
	found, count := false, 0

	var earliest position

	for _, b := range f.blocks {
		start := position{b.StartLine, b.StartCol}
		if s.First.compare(start) <= 0 && start.compare(s.Last) <= 0 && (!found || start.compare(earliest) < 0) {
			found, count, earliest = true, b.Count, start
		}
	}

	return count, found
}

func stripCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("branchcover strip", flag.ContinueOnError)
	planPath := flags.String("plan", "", "the plan the profiles' builds used")

	if done, err := parseFlags(flags, args, out); done || err != nil {
		return err
	}

	if flags.NArg() == 0 {
		return errors.New("strip: no profile given")
	}

	p, err := readPlan(*planPath)
	if err != nil {
		return err
	}

	return strip(p, flags.Args())
}

// strip rewrites each profile as a build without toolexec would give it, and
// leaves one of such a build as it is. It writes none before it has read all, as
// task test runs it again on the same profiles when it fails.
func strip(p *plan, paths []string) error {
	stripped := map[string][]byte{}

	for _, profilePath := range paths {
		read, err := readProfile(p, profilePath)
		if errors.Is(err, errPlain) {
			continue
		}

		if err != nil {
			return err
		}

		var out bytes.Buffer

		fmt.Fprintf(&out, "mode: %s\n", read.mode)

		for _, file := range read.files {
			for _, b := range file.blocks {
				fmt.Fprintf(&out, "%s:%d.%d,%d.%d %d %d\n",
					file.name, b.StartLine, b.StartCol, b.EndLine, b.EndCol, b.NumStmt, b.Count)
			}
		}

		stripped[profilePath] = out.Bytes()
	}

	for profilePath, data := range stripped {
		if err := atomicfile.WriteFile(profilePath, data); err != nil {
			return err
		}
	}

	return nil
}
