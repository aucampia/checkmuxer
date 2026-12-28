package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type branch struct {
	file string
	line int
	kind string
	// detail is the source of the condition, value or type, if it is of one.
	detail string
	count  int
	// unmeasured is set when no block of the profile gives the count.
	unmeasured bool
}

func readExclusions(configPath string) ([]*regexp.Regexp, error) {
	if configPath == "" {
		return nil, nil
	}

	data, err := os.ReadFile(filepath.Clean(configPath))
	if err != nil {
		return nil, err
	}

	var config struct {
		Exclude struct {
			Paths []string `yaml:"paths"`
		} `yaml:"exclude"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("%s: %w", configPath, err)
	}

	excluded := make([]*regexp.Regexp, 0, len(config.Exclude.Paths))

	for _, pattern := range config.Exclude.Paths {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", configPath, err)
		}

		excluded = append(excluded, re)
	}

	return excluded, nil
}

// measure returns every branch of the files in the profile but those
// excluded, sorted.
func measure(p *plan, profilePath string, excluded []*regexp.Regexp) ([]branch, error) {
	read, err := readProfile(p, profilePath)
	if err != nil {
		return nil, err
	}

	// Some branches are told from the difference of two counts.
	if read.mode == "set" {
		return nil, fmt.Errorf("%s: mode set doesn't count: build with -covermode=atomic", profilePath)
	}

	var branches []branch

	for _, file := range read.files {
		name := strings.TrimPrefix(file.name, p.Module+"/")
		if slices.ContainsFunc(excluded, func(re *regexp.Regexp) bool { return re.MatchString(name) }) {
			continue
		}

		if file.plan == nil {
			// Such as one that a generated file's line directives name.
			branches = append(branches, branch{file: name, line: 1, kind: "file", unmeasured: true})

			continue
		}

		for _, planned := range file.plan.Branches {
			b := branch{file: name, line: planned.Line, kind: planned.Kind, detail: planned.Detail}

			if planned.Block != nil {
				count, ok := file.firstIn(planned.Block)
				b.count, b.unmeasured = count, !ok
			} else {
				b.count = file.helpers[planned.Helper]
				if planned.Minus >= 0 {
					b.count -= file.helpers[planned.Minus]
				}
			}

			branches = append(branches, b)
		}
	}

	slices.SortStableFunc(branches, func(a, b branch) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})

	return branches, nil
}

// writeReport writes the branches missed and not measured, each package's coverage and the
// total, which it returns.
func writeReport(out io.Writer, branches []branch) summary {
	packages := map[string]*summary{}

	var total summary

	for _, b := range branches {
		detail := ""
		if b.detail != "" {
			detail = " (" + oneLine(b.detail) + ")"
		}

		if b.unmeasured {
			fmt.Fprintf(out, "%s:%d: %s%s not measured\n", b.file, b.line, b.kind, detail)

			continue
		}

		dir := path.Dir(b.file)
		if packages[dir] == nil {
			packages[dir] = &summary{}
		}

		packages[dir].Total++
		total.Total++

		if b.count > 0 {
			packages[dir].Covered++
			total.Covered++

			continue
		}

		fmt.Fprintf(out, "%s:%d: %s%s never taken\n", b.file, b.line, b.kind, detail)
	}

	for _, dir := range slices.Sorted(maps.Keys(packages)) {
		s := packages[dir]
		fmt.Fprintf(out, "%5.1f%% (%d/%d) %s\n", roundDown(s), s.Covered, s.Total, dir)
	}

	total.Percent = percent(total.Covered, total.Total)
	fmt.Fprintf(out, "Total branch coverage: %.1f%% (%d/%d)\n", roundDown(&total), total.Covered, total.Total)

	return total
}

// roundDown returns s's percentage to one decimal, never up, so that one below a
// threshold doesn't look as if it reached it.
func roundDown(s *summary) float64 {
	if s.Total == 0 {
		return 0
	}

	return float64(1000*s.Covered/s.Total) / 10
}

func percent(covered, total int) float64 {
	if total == 0 {
		return 0
	}

	return 100 * float64(covered) / float64(total)
}
