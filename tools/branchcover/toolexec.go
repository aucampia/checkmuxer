package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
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

	args, originals, err := rewriteArgs(args)
	if err != nil {
		return err
	}

	if err := runTool(ctx, os.Stdout, tool, args); err != nil {
		return err
	}

	return finish(args, originals)
}

func runTool(ctx context.Context, stdout io.Writer, tool string, args []string) error {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, os.Stderr

	err := cmd.Run()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		if exit.Exited() {
			return exitError{exit.ExitCode()}
		}

		// Killed by a signal, the tool couldn't say why it failed.
		return fmt.Errorf("%s: %w", tool, err)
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

	_, err = fmt.Println(markVersion(out.String(), fmt.Sprintf("%x", sha256.Sum256(data))))

	return err
}

// markVersion adds hash to a tool's version line. The go command keys on the
// whole line of a release, but on the content ID of a development version's
// buildID, which must stay the last field and ends with it.
func markVersion(line, hash string) string {
	line = strings.TrimSpace(line)
	if last := line[strings.LastIndex(line, " ")+1:]; strings.HasPrefix(last, "buildID=") {
		return line + "-branchcover-" + hash
	}

	return line + " branchcover=" + hash
}

// rewriteArgs writes a rewritten copy of each source file cover was given
// into the package's build directory, which the go command removes, and
// returns args naming the copies, and the original of each copy.
func rewriteArgs(args []string) ([]string, map[string]string, error) {
	i := slices.Index(args, "-outfilelist")
	if i < 0 || i+1 >= len(args) {
		// Another Go release's cover. The tests and statement coverage don't
		// need the conditions counted, and report fails without them.
		fmt.Fprintln(os.Stderr, "branchcover: cover was given no -outfilelist, so how go runs it has changed: conditions aren't counted")

		return args, nil, nil
	}

	dir := filepath.Join(filepath.Dir(args[i+1]), "branchcover")

	out := slices.Clone(args)
	originals := map[string]string{}

	for j := i + 2; j < len(out); j++ {
		if !strings.HasSuffix(out[j], ".go") {
			continue
		}

		source, err := os.ReadFile(filepath.Clean(out[j]))
		if err != nil {
			return nil, nil, err
		}

		result, err := rewrite(out[j], source)
		if err != nil {
			return nil, nil, err
		}

		if result.helpers == 0 {
			continue
		}

		// The same base name, which the profile names the file by.
		copied := filepath.Join(dir, filepath.Base(out[j]))
		if err := atomicfile.WriteFile(copied, result.source); err != nil {
			return nil, nil, err
		}

		originals[copied] = out[j]
		out[j] = copied
	}

	return out, originals, nil
}

// finish completes each file cover wrote from a copy, and has the compiler take
// it for the original, so that panics and runtime.Caller name that. cover starts
// a file with a line directive naming what it read.
func finish(args []string, originals map[string]string) error {
	if len(originals) == 0 {
		return nil
	}

	list, err := os.ReadFile(filepath.Clean(args[slices.Index(args, "-outfilelist")+1]))
	if err != nil {
		return err
	}

	finished := 0

	for path := range strings.Lines(string(list)) {
		path = strings.TrimSpace(path)

		data, err := os.ReadFile(filepath.Clean(path))
		if err != nil {
			return err
		}

		directive, rest, _ := strings.Cut(string(data), "\n")

		name, ok := strings.CutSuffix(strings.TrimPrefix(directive, "//line "), ":1:1")
		if original := originals[name]; ok && original != "" {
			if err := atomicfile.WriteFile(path, []byte("//line "+original+":1:1\n"+finishMarkers(rest))); err != nil {
				return err
			}

			finished++
		}
	}

	// Else their loops, types and defaults would look never taken.
	if finished != len(originals) {
		return fmt.Errorf("completed %d of %d files, so what cover writes has changed", finished, len(originals))
	}

	return nil
}
