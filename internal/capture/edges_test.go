package capture_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/capture"
	"github.com/aucampia/checkmuxer/internal/runner"
)

func TestLineLogWritesOutAnOverlongLine(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	long := strings.Repeat("x", 64*1024)
	if _, err := capture.NewLineLog(f).Write([]byte(long)); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(path)
	if err != nil || string(got) != long+"\n" {
		t.Errorf("log holds %d bytes before Flush, %v", len(got), err)
	}
}

func TestLineLogKeepsItsFirstError(t *testing.T) {
	t.Parallel()

	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	log := capture.NewLineLog(f)
	if n, err := log.Write([]byte("a\n")); n != 2 || err != nil {
		t.Errorf("Write = %d, %v", n, err)
	}

	first := log.Err()
	if first == nil {
		t.Fatal("no error writing to a closed file")
	}

	if _, err := log.Write([]byte("b\n")); err != nil || !errors.Is(log.Err(), first) {
		t.Errorf("Write, Err = %v, %v", err, log.Err())
	}
}

type countingWriter struct{ calls int }

func (w *countingWriter) Write([]byte) (int, error) {
	w.calls++

	return 0, errors.New("closed stdout")
}

// chunks reads one chunk per call.
type chunks []string

func (c *chunks) Read(p []byte) (int, error) {
	if len(*c) == 0 {
		return 0, io.EOF
	}

	n := copy(p, (*c)[0])
	*c = (*c)[1:]

	return n, nil
}

func TestTeeStopsWritingToAFailedOutputButKeepsTheLog(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")
	out := &countingWriter{}

	outErr, logErr := capture.Tee(&chunks{"a\n", "b\n"}, out, path)
	if outErr == nil || logErr != nil || out.calls != 1 {
		t.Errorf("Tee = %v, %v after %d writes", outErr, logErr, out.calls)
	}

	if got, err := os.ReadFile(path); err != nil || string(got) != "a\nb\n" {
		t.Errorf("log = %q, %v", got, err)
	}
}

func TestReadTailOfALineLongerThanItReads(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte("abcdefghij"), 0o600); err != nil {
		t.Fatal(err)
	}

	tail := runner.NewTail(10, 1000)
	if err := capture.ReadTail(path, 4, tail); err != nil {
		t.Fatal(err)
	}

	if got := tail.String(); !strings.Contains(got, "left out") || !strings.HasSuffix(got, "\nghij\n") {
		t.Errorf("tail = %q", got)
	}
}

func TestReadTailFailsOnALogItCantOpen(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := capture.ReadTail(filepath.Join(file, "log"), 10, runner.NewTail(10, 100)); !errors.Is(err, unix.ENOTDIR) {
		t.Errorf("ReadTail = %v", err)
	}
}

func TestCollectorWithNoStreams(t *testing.T) {
	t.Parallel()

	stop := make(chan struct{})
	close(stop)

	ready := false
	log := filepath.Join(t.TempDir(), "log")

	c := capture.Collector{Log: log, Stop: stop, Ready: func() { ready = true }}
	if err := c.Run(); err != nil || !ready {
		t.Errorf("Run = %v, ready %v", err, ready)
	}

	if got, err := os.ReadFile(log); err != nil || len(got) != 0 {
		t.Errorf("log = %q, %v", got, err)
	}
}

func TestCollectorIsNeverReadyWithoutEveryFIFO(t *testing.T) {
	t.Parallel()

	fifos := mkfifos(t, "stdout")
	missing := filepath.Join(t.TempDir(), "stderr")

	// Closed, so that a Run that didn't fail would still return.
	stop := make(chan struct{})
	close(stop)

	c := capture.Collector{
		Stop:    stop,
		Streams: []capture.Stream{{FIFO: fifos[0], Echo: &bytes.Buffer{}}, {FIFO: missing, Echo: &bytes.Buffer{}}},
		Log:     filepath.Join(t.TempDir(), "log"),
		Ready:   func() { t.Error("ready") },
	}

	err := c.Run()
	if pe, ok := errors.AsType[*os.PathError](err); !ok || pe.Path != missing {
		t.Errorf("Run = %v", err)
	}
}

func TestCollectorReportsAStreamItCantRead(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" {
		t.Skip("elsewhere, a regular file may take a read deadline")
	}

	// A regular file takes no read deadline, unlike a FIFO.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	close(stop)

	c := capture.Collector{
		Streams: []capture.Stream{{FIFO: file, Echo: &bytes.Buffer{}}},
		Log:     filepath.Join(t.TempDir(), "log"),
		Stop:    stop,
	}
	if err := c.Run(); !errors.Is(err, os.ErrNoDeadline) {
		t.Errorf("Run = %v", err)
	}
}
