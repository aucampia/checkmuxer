package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/tools/cover"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// sourceFile is a file of a profile, in the original source's positions.
type sourceFile struct {
	// name is the file's path in the module, with slashes.
	name   string
	source []byte
	blocks []cover.ProfileBlock
	// counted is whether the file has helpers, as all but generated ones do.
	counted bool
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
	counted := false

	var plain error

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
		if errors.Is(err, errPlain) {
			plain = cmp.Or(plain, err)

			continue
		}

		if err != nil {
			return nil, err
		}

		counted = counted || file.counted
		result.mode = p.Mode
		result.files = append(result.files, file)
		result.names = append(result.names, p.FileName)
	}

	// Not errPlain, as the profile isn't one of a plain build.
	if plain != nil && counted {
		return nil, fmt.Errorf("%s: other files were counted, but %s", profilePath, plain.Error())
	}

	return result, plain
}

func newSourceFile(name string, source []byte, blocks []cover.ProfileBlock) (sourceFile, error) {
	result, err := rewrite(name, source)
	if err != nil {
		return sourceFile{}, err
	}

	file := sourceFile{name: name, source: source, counted: result.helpers > 0}
	helpers := map[int]int{}
	stamp := [2]int{}

	for _, b := range blocks {
		if b.StartLine > result.lines {
			helper := b.StartLine - result.lines - 1

			helpers[helper] = b.Count
			if helper == result.helpers-1 {
				stamp = [2]int{b.StartCol, b.EndCol}
			}

			continue
		}

		b.StartCol = result.originalColumn(b.StartLine, b.StartCol)
		b.EndCol = result.originalColumn(b.EndLine, b.EndCol)
		file.blocks = append(file.blocks, b)
	}

	if len(helpers) == 0 && result.helpers > 0 {
		return sourceFile{}, fmt.Errorf("%s: %w", name, errPlain)
	}

	if len(helpers) != result.helpers || stamp != result.stamp {
		return sourceFile{}, fmt.Errorf("%s has changed since the profile was made: run the tests again", name)
	}

	for _, b := range result.branches {
		if b.helper < 0 {
			file.branches = append(file.branches, branch{file: name, line: b.line, kind: b.kind, detail: b.detail, unmeasured: true})

			continue
		}

		count := helpers[b.helper]
		if b.minus >= 0 {
			count -= helpers[b.minus]
		}

		file.branches = append(file.branches, branch{file: name, line: b.line, kind: b.kind, detail: b.detail, count: count})
	}

	return file, nil
}

// strip rewrites each profile as a build without toolexec would give it, and
// leaves one of such a build as it is. It writes none before it has read all, as
// task test runs it again on the same profiles when it fails.
func strip(root string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("strip: no profile given")
	}

	stripped := map[string][]byte{}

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

		stripped[profilePath] = out.Bytes()
	}

	for profilePath, data := range stripped {
		if err := atomicfile.WriteFile(profilePath, data); err != nil {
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

	if module := modfile.ModulePath(data); module != "" {
		return module, nil
	}

	return "", errors.New("go.mod names no module")
}
