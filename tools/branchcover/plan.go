package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// plan is what prepare decided for each file, which toolexec builds and strip and
// report read, so that none has to decide it again.
type plan struct {
	// Module is the path of the main module, if the packages are in one.
	Module string `json:"module"`
	// Files are by the name a profile gives them: the package's path, and the
	// file's base name.
	Files map[string]*filePlan `json:"files"`
}

type filePlan struct {
	// Path is the source's absolute path, and Hash the source's.
	Path string `json:"path"`
	Hash string `json:"hash"`
	// Rewritten is what cover is to read instead. A generated file has none.
	Rewritten []byte `json:"rewritten,omitempty"`
	// Lines is how many lines the source has. Helper i is on line Lines+1+i.
	Lines   int `json:"lines"`
	Helpers int `json:"helpers"`
	// Stamp is the columns where the block of the last helper, which nothing
	// calls, starts and ends. It depends on all that is rewritten, so it tells
	// whether a profile was made from this: a profile has only positions and
	// counts.
	Stamp      [2]int          `json:"stamp"`
	Insertions []insertion     `json:"insertions,omitempty"`
	Branches   []plannedBranch `json:"branches,omitempty"`
}

// plannedBranch is a branch, and what counts it: helper functions that rewrite
// adds, or else a block of cover's.
type plannedBranch struct {
	Line int    `json:"line"`
	Kind string `json:"kind"`
	// Detail is the source of the condition, value or type, if it is of one.
	Detail string `json:"detail,omitempty"`
	// The count is that of Helper less that of Minus, or Helper's alone when
	// Minus is negative.
	Helper int `json:"helper"`
	Minus  int `json:"minus"`
	// Block is where the block starts, when no helper counts it.
	Block *span `json:"block,omitempty"`
}

type position struct {
	Line int `json:"line"`
	Col  int `json:"col"`
}

func (p position) compare(q position) int {
	return cmp.Or(cmp.Compare(p.Line, q.Line), cmp.Compare(p.Col, q.Col))
}

// span is from its first position to its last, that included.
type span struct {
	First position `json:"first"`
	Last  position `json:"last"`
}

func prepareCommand(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("branchcover prepare", flag.ContinueOnError)
	planPath := flags.String("plan", "", "the file to write the plan to")

	var buildFlags []string

	flags.Func("build-flag", "a flag the tests are built with, such as -race or -tags=x; can be repeated", func(value string) error {
		buildFlags = append(buildFlags, value)

		return nil
	})

	if done, err := parseFlags(flags, args, out); done || err != nil {
		return err
	}

	if *planPath == "" {
		return errPlanRequired
	}

	p, err := prepare(ctx, ".", buildFlags, flags.Args())
	if err != nil {
		return err
	}

	data, err := json.Marshal(p)
	if err != nil {
		return err
	}

	return atomicfile.WriteFile(*planPath, data)
}

var errPlanRequired = errors.New("--plan is required")

func readPlan(planPath string) (*plan, error) {
	if planPath == "" {
		return nil, errPlanRequired
	}

	data, err := os.ReadFile(filepath.Clean(planPath))
	if err != nil {
		return nil, err
	}

	var p plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", planPath, err)
	}

	return &p, nil
}

// prepare type-checks the packages patterns name, from dir, and plans the
// rewriting of their files.
func prepare(ctx context.Context, dir string, buildFlags, patterns []string) (*plan, error) {
	var mu sync.Mutex

	// As they were parsed, whatever happens to the files.
	sources := map[string][]byte{}
	fset := token.NewFileSet()

	loaded, err := packages.Load(&packages.Config{
		Context: ctx,
		Dir:     dir,
		Fset:    fset,
		Mode: packages.NeedName | packages.NeedModule | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedExportFile | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedTypesSizes,
		BuildFlags: buildFlags,
		ParseFile: func(fset *token.FileSet, name string, source []byte) (*ast.File, error) {
			mu.Lock()
			sources[name] = source
			mu.Unlock()

			return parser.ParseFile(fset, name, source, parser.ParseComments|parser.AllErrors|parser.SkipObjectResolution)
		},
	}, patterns...)
	if err != nil {
		return nil, err
	}

	p := &plan{Files: map[string]*filePlan{}}

	var problems []error

	for _, pkg := range loaded {
		for _, problem := range pkg.Errors {
			problems = append(problems, problem)
		}

		if len(pkg.Errors) > 0 {
			continue
		}

		for _, name := range pkg.GoFiles {
			// What is compiled is what cgo makes of it.
			if !slices.Contains(pkg.CompiledGoFiles, name) {
				problems = append(problems, fmt.Errorf("%s: uses cgo, which can't be measured", name))
			}
		}

		if pkg.Module != nil && pkg.Module.Main {
			p.Module = pkg.Module.Path
		}

		for _, file := range pkg.Syntax {
			name := fset.PositionFor(file.FileStart, false).Filename

			planned, err := planFile(fset, file, sources[name], pkg.TypesInfo)
			if err != nil {
				problems = append(problems, err)

				continue
			}

			p.Files[path.Join(pkg.PkgPath, filepath.Base(name))] = planned
		}
	}

	if len(p.Files) == 0 && len(problems) == 0 {
		return nil, fmt.Errorf("no Go files in %s", strings.Join(patterns, " "))
	}

	return p, errors.Join(problems...)
}

func hash(source []byte) string { return fmt.Sprintf("%x", sha256.Sum256(source)) }

var directive = regexp.MustCompile(`^/[/*]line .*:\d+(\*/)?$`)

// lineDirective returns where file's first line directive is, if it has one.
func lineDirective(fset *token.FileSet, file *ast.File) string {
	for _, group := range file.Comments {
		for _, comment := range group.List {
			at := fset.PositionFor(comment.Pos(), false)
			if directive.MatchString(comment.Text) && (at.Column == 1 || comment.Text[1] == '*') {
				return at.String()
			}
		}
	}

	return ""
}
