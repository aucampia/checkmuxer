package runner

import (
	"bytes"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Tail keeps the last lines written to its writers, within a line and a
// byte limit. Each writer keeps its own partial line, so lines from stdout
// and stderr don't mix.
type Tail struct {
	MaxLines int
	MaxBytes int

	mu      sync.Mutex
	lines   [][]byte
	writers []*tailWriter
	dropped bool
}

type tailWriter struct {
	t       *Tail
	partial []byte
}

// NewTail returns a Tail that keeps at most maxLines lines and maxBytes bytes.
func NewTail(maxLines, maxBytes int) *Tail {
	return &Tail{MaxLines: maxLines, MaxBytes: maxBytes}
}

// LeftOut marks the tail as missing earlier output, as when only the end of
// a file was read into it.
func (t *Tail) LeftOut() {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.dropped = true
}

// Writer returns a new writer into the tail, for one stream.
func (t *Tail) Writer() io.Writer { return t.writer() }

// Add writes p into the tail, as a stream of its own.
func (t *Tail) Add(p []byte) { t.writer().add(p) }

func (t *Tail) writer() *tailWriter {
	t.mu.Lock()
	defer t.mu.Unlock()

	w := &tailWriter{t: t}
	t.writers = append(t.writers, w)

	return w
}

// Write implements io.Writer. It never fails.
func (w *tailWriter) Write(p []byte) (int, error) {
	w.add(p)

	return len(p), nil
}

func (w *tailWriter) add(p []byte) {
	t := w.t

	t.mu.Lock()
	defer t.mu.Unlock()

	data := p
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			w.partial = append(w.partial, data...)
			break
		}

		line := slices.Concat(w.partial, data[:i+1])
		w.partial = nil
		t.push(line)
		data = data[i+1:]
	}

	// A huge line with no newline would otherwise grow without bound.
	if len(w.partial) > t.MaxBytes {
		w.partial = w.partial[len(w.partial)-t.MaxBytes:]
		t.dropped = true
	}
}

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)

// String returns the tail as valid UTF-8 without terminal escape codes, cut
// at a line boundary to fit MaxBytes, with a marker when lines were dropped.
func (t *Tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()

	var buf bytes.Buffer
	for _, l := range t.lines {
		buf.Write(l)
	}

	for _, w := range t.writers {
		if len(w.partial) > 0 {
			buf.Write(w.partial)
			buf.WriteByte('\n')
		}
	}

	text := ansiEscape.ReplaceAllString(buf.String(), "")
	dropped := t.dropped

	for len(text) > t.MaxBytes {
		dropped = true

		i := strings.IndexByte(text, '\n')
		if i < 0 || i == len(text)-1 {
			text = text[len(text)-t.MaxBytes:]
			break
		}

		text = text[i+1:]
	}

	// Cutting can split a rune, so this comes last.
	text = strings.ToValidUTF8(text, "\uFFFD")

	if dropped {
		text = "... (earlier output left out) ...\n" + text
	}

	return text
}

// push must be called with mu held.
func (t *Tail) push(line []byte) {
	t.lines = append(t.lines, line)
	if len(t.lines) > t.MaxLines {
		t.lines = t.lines[len(t.lines)-t.MaxLines:]
		t.dropped = true
	}
}
