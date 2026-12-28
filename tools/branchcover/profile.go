package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/tools/cover"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// sourceFile is a file of a profile, in the original source's positions.
type sourceFile struct {
	// name is the file's path in the module, with slashes.
	name   string
	source []byte
	blocks []cover.ProfileBlock
	// branches are those the helpers count.
	branches []branch
}

type profile struct {
	mode  string
	files []sourceFile
	// names are the files' names as the profile gives them.
	names []string
}

// errPlain is a file without the helpers' counts.
var errPlain = errors.New("no condition was counted: was it built with branchcover toolexec?")

// readProfile reads the profile at profilePath, of the module at root, built
// with toolexec, taking the helpers' blocks out of it and giving the others
// the columns they have in the original sources.
func readProfile(root, profilePath string) (*profile, error) {
	module, err := modulePath(root)
	if err != nil {
		return nil, err
	}

	parsed, err := cover.ParseProfiles(profilePath)
	if err != nil {
		return nil, err
	}

	result := &profile{mode: "atomic"}

	for _, p := range parsed {
		name, ok := strings.CutPrefix(p.FileName, module+"/")
		if !ok {
			return nil, fmt.Errorf("%s: %s is outside the module %s", profilePath, p.FileName, module)
		}

		source, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}

		file, err := newSourceFile(name, source, p.Blocks)
		if err != nil {
			return nil, err
		}

		result.mode = p.Mode
		result.files = append(result.files, file)
		result.names = append(result.names, p.FileName)
	}

	return result, nil
}

func newSourceFile(name string, source []byte, blocks []cover.ProfileBlock) (sourceFile, error) {
	result, err := rewrite(path.Base(name), source)
	if err != nil {
		return sourceFile{}, err
	}

	file := sourceFile{name: name, source: source}
	helpers := map[int]int{}

	for _, b := range blocks {
		if b.StartLine > result.lines {
			helpers[b.StartLine-result.lines-1] = b.Count

			continue
		}

		b.StartCol = result.originalColumn(b.StartLine, b.StartCol)
		b.EndCol = result.originalColumn(b.EndLine, b.EndCol)
		file.blocks = append(file.blocks, b)
	}

	if len(helpers) == 0 && result.helpers > 0 {
		return sourceFile{}, fmt.Errorf("%s: %w", name, errPlain)
	}

	for i := range result.helpers {
		if _, ok := helpers[i]; !ok || len(helpers) != result.helpers {
			return sourceFile{}, fmt.Errorf("%s: the counts aren't where this source has them: "+
				"it has changed since the profile was made, so run the tests again", name)
		}
	}

	for _, b := range result.branches {
		count := helpers[b.helper]
		if b.minus >= 0 {
			count -= helpers[b.minus]
		}

		file.branches = append(file.branches, branch{file: name, line: b.line, kind: b.kind, detail: b.detail, count: count})
	}

	return file, nil
}

// strip rewrites each profile as a build without toolexec would give it, and
// leaves one of such a build as it is.
func strip(root string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("strip: no profile given")
	}

	for _, profilePath := range paths {
		p, err := readProfile(root, profilePath)
		if errors.Is(err, errPlain) {
			continue
		}

		if err != nil {
			return err
		}

		var out bytes.Buffer

		fmt.Fprintf(&out, "mode: %s\n", p.mode)

		for i, file := range p.files {
			for _, b := range file.blocks {
				fmt.Fprintf(&out, "%s:%d.%d,%d.%d %d %d\n",
					p.names[i], b.StartLine, b.StartCol, b.EndLine, b.EndCol, b.NumStmt, b.Count)
			}
		}

		if err := atomicfile.WriteFile(profilePath, out.Bytes()); err != nil {
			return err
		}
	}

	return nil
}

func modulePath(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}

	for line := range strings.Lines(string(data)) {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}

	return "", errors.New("go.mod names no module")
}
