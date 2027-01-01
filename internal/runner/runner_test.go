package runner_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/runner"
)

func run(t *testing.T, tail *runner.Tail, argv ...string) (runner.Result, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	res, err := runner.Run(t.Context(), argv, runner.Options{Stdout: &stdout, Stderr: &stderr, Tail: tail})
	if err != nil {
		t.Fatal(err)
	}

	return res, stdout.String(), stderr.String()
}

func TestExitCodes(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	notExecutable := filepath.Join(dir, "script")

	if err := os.WriteFile(notExecutable, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		argv   []string
		want   int
		signal syscall.Signal
	}{
		{"success", []string{"true"}, 0, 0},
		{"failure", []string{"sh", "-c", "exit 9"}, 9, 0},
		{"killed by SIGTERM", []string{"sh", "-c", "kill -TERM $$"}, 128 + 15, syscall.SIGTERM},
		{"killed by SIGKILL", []string{"sh", "-c", "kill -KILL $$"}, 128 + 9, syscall.SIGKILL},
		{"not found", []string{"no-such-command-checkmuxer"}, runner.ExitNotFound, 0},
		{"not executable", []string{notExecutable}, runner.ExitCannotExecute, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, tail := range []*runner.Tail{nil, runner.NewTail(10, 1000)} {
				res, _, _ := run(t, tail, tt.argv...)
				if res.ExitCode != tt.want || res.Signal != tt.signal {
					t.Errorf("tail %v: result = %+v, want exit %d, signal %v", tail != nil, res, tt.want, tt.signal)
				}
			}
		})
	}
}

func TestStreamsStayApartAndBothReachTheTail(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(10, 1000)

	_, stdout, stderr := run(t, tail, "sh", "-c", "printf 'out1\\n'; printf 'err1\\n' >&2; printf 'out2'")

	if stdout != "out1\nout2" || stderr != "err1\n" {
		t.Errorf("stdout = %q, stderr = %q", stdout, stderr)
	}

	got := tail.String()
	for _, want := range []string{"out1\n", "err1\n", "out2\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("tail = %q, want it to hold %q", got, want)
		}
	}
}

func TestStdinReachesTheCommand(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer

	_, err := runner.Run(t.Context(), []string{"cat"}, runner.Options{
		Stdin: strings.NewReader("piped\n"), Stdout: &stdout, Stderr: io.Discard,
	})
	if err != nil || stdout.String() != "piped\n" {
		t.Errorf("stdout = %q, err = %v", stdout.String(), err)
	}
}

func TestTailKeepsTheLastLines(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(3, 1000)
	w := tail.Writer()

	for _, l := range []string{"1\n", "2\n", "3\n", "4\n", "5\n"} {
		write(t, w, []byte(l))
	}

	if got, want := tail.String(), "... (earlier output left out) ...\n3\n4\n5\n"; got != want {
		t.Errorf("tail = %q, want %q", got, want)
	}
}

func TestTailCutsAtALineToFitTheByteLimit(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(100, 10)
	write(t, tail.Writer(), []byte("aaaa\nbbbb\ncccc\n"))

	if got, want := tail.String(), "... (earlier output left out) ...\nbbbb\ncccc\n"; got != want {
		t.Errorf("tail = %q, want %q", got, want)
	}
}

func TestTailStripsEscapesAndInvalidUTF8(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(10, 1000)
	write(t, tail.Writer(), []byte("\x1b[31mred\x1b[0m \x1b]8;;https://x\x07link\x1b]8;;\x07 \xff\n"))

	if got, want := tail.String(), "red link �\n"; got != want {
		t.Errorf("tail = %q, want %q", got, want)
	}
}

func TestTailKeepsLinesOfTwoStreamsWhole(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(10, 1000)
	out, errw := tail.Writer(), tail.Writer()

	write(t, out, []byte("hello "))
	write(t, errw, []byte("warning\n"))
	write(t, out, []byte("world\n"))

	if got, want := tail.String(), "warning\nhello world\n"; got != want {
		t.Errorf("tail = %q, want %q", got, want)
	}
}

func TestTailBoundsALineWithoutNewline(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(10, 8)
	write(t, tail.Writer(), bytes.Repeat([]byte("x"), 100))

	got := tail.String()
	body := strings.TrimPrefix(got, "... (earlier output left out) ...\n")

	if body == got || len(body) > 8 || strings.Trim(body, "x\n") != "" || !strings.HasSuffix(body, "x\n") {
		t.Errorf("tail = %q, want the marker and at most 8 bytes of the line", got)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestTailGetsEverythingWhenStdoutFails(t *testing.T) {
	t.Parallel()

	tail := runner.NewTail(10, 1000)

	var stderr bytes.Buffer

	res, err := runner.Run(t.Context(), []string{"sh", "-c", "echo one; echo two; echo three"}, runner.Options{
		Stdout: failingWriter{}, Stderr: &stderr, Tail: tail,
	})
	if err != nil {
		t.Fatal(err)
	}

	if res.ExitCode != 0 || res.Signal != 0 {
		t.Errorf("result = %+v, want exit 0", res)
	}

	if !errors.Is(res.OutputErr, syscall.EPIPE) {
		t.Errorf("OutputErr = %v, want EPIPE", res.OutputErr)
	}

	if got := tail.String(); got != "one\ntwo\nthree\n" {
		t.Errorf("tail = %q", got)
	}
}

func write(t *testing.T, w io.Writer, p []byte) {
	t.Helper()

	if _, err := w.Write(p); err != nil {
		t.Fatal(err)
	}
}

// closedOutput fails every write, and makes the file written once one came.
type closedOutput struct {
	writes  int
	written string
}

func (c *closedOutput) Write([]byte) (int, error) {
	c.writes++
	if err := os.WriteFile(c.written, nil, 0o600); err != nil {
		return 0, err
	}

	return 0, errors.New("closed stdout")
}

func TestAFailedOutputIsWrittenNoMore(t *testing.T) {
	t.Parallel()

	stdout := &closedOutput{written: filepath.Join(t.TempDir(), "written")}
	tail := runner.NewTail(10, 1000)

	// b comes once a was written, so each line is copied on its own.
	script := `echo a; i=0; while [ ! -e "$1" ] && [ $i -lt 500 ]; do sleep 0.01; i=$((i+1)); done; echo b`
	res, err := runner.Run(t.Context(), []string{"sh", "-c", script, "sh", stdout.written},
		runner.Options{Stdout: stdout, Stderr: io.Discard, Tail: tail})
	if err != nil {
		t.Fatal(err)
	}

	if res.ExitCode != 0 || res.OutputErr == nil || stdout.writes != 1 || tail.String() != "a\nb\n" {
		t.Errorf("result %+v, %d writes, tail %q", res, stdout.writes, tail.String())
	}
}

// A binary this system can't run isn't handed to a shell as a script.
func TestRunOfABinaryItCannotRun(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "binary")
	//nolint:gosec // The test runs it.
	if err := os.WriteFile(path, []byte("\x7fELF\x00\x00echo ran\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	res, stdout, _ := run(t, nil, path)
	if res.ExitCode != runner.ExitCannotExecute || res.StartErr == nil || stdout != "" {
		t.Errorf("result = %+v, stdout = %q, want it not run", res, stdout)
	}
}
