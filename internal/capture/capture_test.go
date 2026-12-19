package capture_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/runner"
)

func TestTeeCopiesAndLogs(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "s", "log")

	var out bytes.Buffer
	if outErr, logErr := capture.Tee(strings.NewReader("a\nb\nno newline"), &out, path); outErr != nil || logErr != nil {
		t.Fatal(outErr, logErr)
	}

	logged := readFile(t, path)
	if out.String() != "a\nb\nno newline" || string(logged) != "a\nb\nno newline\n" {
		t.Errorf("out = %q, log = %q", out.String(), logged)
	}
}

func TestTeesInParallelKeepLinesWhole(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")
	line := strings.Repeat("x", 3000) + "\n"

	var wg sync.WaitGroup

	for range 16 {
		wg.Go(func() {
			var out bytes.Buffer
			if outErr, logErr := capture.Tee(strings.NewReader(strings.Repeat(line, 50)), &out, path); outErr != nil || logErr != nil {
				t.Error(outErr, logErr)
			}
		})
	}

	wg.Wait()

	logged := readFile(t, path)
	for i, l := range strings.Split(strings.TrimSuffix(string(logged), "\n"), "\n") {
		if l+"\n" != line {
			t.Fatalf("line %d is %d bytes, want whole lines", i, len(l))
		}
	}
}

func TestTeeWithAnUnwritableLogStillCopies(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	outErr, logErr := capture.Tee(strings.NewReader("kept\n"), &out, "/dev/null/log")
	if outErr != nil || logErr == nil || out.String() != "kept\n" {
		t.Errorf("outErr = %v, logErr = %v, out = %q", outErr, logErr, out.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, syscall.EPIPE }

func TestTeeWithAFailingOutStillLogs(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")

	outErr, logErr := capture.Tee(strings.NewReader("one\ntwo\n"), failingWriter{}, path)
	if !errors.Is(outErr, syscall.EPIPE) || logErr != nil {
		t.Errorf("outErr = %v, logErr = %v", outErr, logErr)
	}

	logged, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if string(logged) != "one\ntwo\n" {
		t.Errorf("log = %q", logged)
	}
}

func TestReadTailStartsAtALine(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte("first line\nsecond\nthird\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tail := runner.NewTail(100, 1000)
	if err := capture.ReadTail(path, 12, tail); err != nil {
		t.Fatal(err)
	}

	if got, want := tail.String(), "... (earlier output left out) ...\nthird\n"; got != want {
		t.Errorf("tail = %q, want %q", got, want)
	}

	empty := runner.NewTail(10, 100)
	if err := capture.ReadTail(path+".missing", 10, empty); err != nil || empty.String() != "" {
		t.Errorf("missing log: %v, %q", err, empty.String())
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return data
}
