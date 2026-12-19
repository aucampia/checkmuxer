// Package capture keeps a session's log: `tee` appends to it, and `end`
// reads its tail.
package capture

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/aucampia/checkmuxer/internal/runner"
)

// maxPartial bounds a line without a newline, which is written out once it
// grows this long.
const maxPartial = 64 * 1024

// LineLog writes to a log whole lines at a time, so that writers in
// parallel, appending to the same file, don't split each other's lines.
// It never fails a write: the first error is kept for Close to return.
type LineLog struct {
	f       *os.File
	pending []byte
	err     error
}

// NewLineLog appends to f, which LineLog doesn't close.
func NewLineLog(f *os.File) *LineLog { return &LineLog{f: f} }

// Write implements io.Writer. It never fails: Err has the log's first
// error.
func (l *LineLog) Write(p []byte) (int, error) {
	l.put(p)

	return len(p), nil
}

func (l *LineLog) put(p []byte) {
	l.pending = append(l.pending, p...)
	if i := bytes.LastIndexByte(l.pending, '\n'); i >= 0 {
		l.write(l.pending[:i+1])
		l.pending = append(l.pending[:0], l.pending[i+1:]...)
	}

	if len(l.pending) >= maxPartial {
		l.Flush()
	}
}

// Flush writes out a partial line, ending it.
func (l *LineLog) Flush() {
	if len(l.pending) > 0 {
		l.write(append(l.pending, '\n'))
		l.pending = l.pending[:0]
	}
}

// Err is the first error writing to the log.
func (l *LineLog) Err() error { return l.err }

func (l *LineLog) write(p []byte) {
	if l.f == nil || l.err != nil {
		return
	}

	if _, err := l.f.Write(p); err != nil {
		l.err = err
	}
}

// Tee copies r to out as it comes, and appends it to the log at path whole
// lines at a time. Neither failing stops the copy into the other. After r
// ends, it returns out's first error, and the log's first error or r's.
func Tee(r io.Reader, out io.Writer, path string) (outErr, logErr error) {
	f, openErr := openLog(path)
	log := NewLineLog(f)
	echo := &writerNoFail{w: out}

	_, readErr := io.Copy(io.MultiWriter(echo, log), r)
	log.Flush()

	errs := []error{openErr, log.Err(), readErr}
	if f != nil {
		errs = append(errs, f.Close())
	}

	for _, err := range errs {
		if err != nil {
			return echo.err, err
		}
	}

	return echo.err, nil
}

// writerNoFail keeps a failing writer, such as a closed stdout, from
// stopping a copy that still has a log to write. It keeps the first error,
// and writes nothing more after it.
type writerNoFail struct {
	w   io.Writer
	err error
}

func (w *writerNoFail) Write(p []byte) (int, error) {
	w.put(p)

	return len(p), nil
}

func (w *writerNoFail) put(p []byte) {
	if w.err == nil {
		_, w.err = w.w.Write(p)
	}
}

func openLog(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}

	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
}

// ReadTail reads the end of the log at path into tail, reading at most
// maxBytes from the end and starting at a line. A missing log is empty.
func ReadTail(path string, maxBytes int64, tail *runner.Tail) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}

	var start int64
	if info.Size() > maxBytes {
		start = info.Size() - maxBytes
	}

	data := make([]byte, info.Size()-start)
	if _, err := f.ReadAt(data, start); err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	if start > 0 {
		tail.LeftOut()

		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		}
	}

	_, err = tail.Writer().Write(data)

	return err
}
