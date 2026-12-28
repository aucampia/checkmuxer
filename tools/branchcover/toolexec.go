package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

// exitError is the exit status of a tool toolexec ran, which has said why.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// toolexec runs a tool of the go command, as its -toolexec has it, rewriting
// the files cover instruments.
func toolexec(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("toolexec: no tool given")
	}

	tool, args := args[0], args[1:]
	if strings.TrimSuffix(filepath.Base(tool), ".exe") != "cover" {
		return runTool(ctx, os.Stdout, tool, args)
	}

	if slices.Equal(args, []string{"-V=full"}) {
		return version(ctx, tool, args)
	}

	args, err := rewriteArgs(args)
	if err != nil {
		return err
	}

	return runTool(ctx, os.Stdout, tool, args)
}

func runTool(ctx context.Context, stdout io.Writer, tool string, args []string) error {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, os.Stderr

	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitError{exit.ExitCode()}
	}

	return err
}

// version adds this program's hash to cover's version, which the go command
// keys its build cache on, so that neither a plain build nor one by another
// version of this program is used for this one.
func version(ctx context.Context, tool string, args []string) error {
	var out bytes.Buffer
	if err := runTool(ctx, &out, tool, args); err != nil {
		return err
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}

	data, err := os.ReadFile(filepath.Clean(self))
	if err != nil {
		return err
	}

	_, err = fmt.Printf("%s branchcover=%x\n", strings.TrimSpace(out.String()), sha256.Sum256(data))

	return err
}

// rewriteArgs writes a rewritten copy of each source file cover was given
// into the package's build directory, which the go command removes, and
// returns args naming the copies.
func rewriteArgs(args []string) ([]string, error) {
	i := slices.Index(args, "-outfilelist")
	if i < 0 || i+1 >= len(args) {
		// Another Go release's cover. The tests and statement coverage don't
		// need the conditions counted, and report fails without them.
		fmt.Fprintln(os.Stderr, "branchcover: cover was given no -outfilelist, so how go runs it has changed: conditions aren't counted")

		return args, nil
	}

	dir := filepath.Join(filepath.Dir(args[i+1]), "branchcover")

	out := slices.Clone(args)

	for j := i + 2; j < len(out); j++ {
		if !strings.HasSuffix(out[j], ".go") {
			continue
		}

		source, err := os.ReadFile(filepath.Clean(out[j]))
		if err != nil {
			return nil, err
		}

		result, err := rewrite(filepath.Base(out[j]), source)
		if err != nil {
			return nil, err
		}

		if len(result.conditions) == 0 {
			continue
		}

		named, err := nameOriginal(result.source, out[j])
		if err != nil {
			return nil, err
		}

		// The same base name, which the profile names the file by.
		copied := filepath.Join(dir, filepath.Base(out[j]))
		if err := atomicfile.WriteFile(copied, named); err != nil {
			return nil, err
		}

		out[j] = copied
	}

	return out, nil
}

// nameOriginal has the compiler take source for the file at path, so that
// panics and runtime.Caller name it. The directive follows the package
// clause, which leaves every line where it is; cover ignores it.
func nameOriginal(source []byte, path string) ([]byte, error) {
	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, path, source, parser.PackageClauseOnly)
	if err != nil {
		return nil, err
	}

	end := fset.PositionFor(file.Name.End(), false)
	directive := fmt.Sprintf("/*line %s:%d:%d*/", path, end.Line, end.Column)

	return slices.Concat(source[:end.Offset], []byte(directive), source[end.Offset:]), nil
}
