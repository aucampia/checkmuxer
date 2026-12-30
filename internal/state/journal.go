// Package state keeps the journal that checkmuxer's commands share, as
// docs/state.md describes.
package state

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const journalFile = "journal.jsonl"

// Events in the journal.
const (
	EventStart   = "start"
	EventCreated = "created"
	// EventCreateFailed records that a session's check run couldn't be
	// created.
	EventCreateFailed = "create_failed"
	EventCompleted    = "completed"
	EventOpened       = "opened"
	EventJoined       = "joined"
	EventLeft         = "left"
	EventClosing      = "closing"
	// EventCollector records the collector `begin --fifo` started.
	EventCollector = "collector"
	// EventCollectorStopped is appended by the collector once it has read
	// everything, or by begin when it couldn't start one.
	EventCollectorStopped = "collector_stopped"
	// EventUnreported records a begin that couldn't report, so that findings
	// makes no check run of its own in its place.
	EventUnreported = "unreported"
	// EventEndUnreported records an end that couldn't report, so that
	// findings adds nothing to a check no end is left to complete.
	EventEndUnreported = "end_unreported"
	// EventDocument records a document of findings that findings added to a
	// session.
	EventDocument = "document"
	// EventFinalized records that `finalize` wrote the step summary of the
	// check runs started until then.
	EventFinalized = "finalized"
)

// Where a session's output goes to the job log.
const (
	JobLogLive  = "live"
	JobLogAtEnd = "at-end"
)

// Record is one line of the journal.
type Record struct {
	Event string    `json:"event"`
	Key   string    `json:"key"`
	At    time.Time `json:"at"`
	Name  string    `json:"name,omitempty"`
	// CheckName, on start and opened in a namespace, is the check run's name.
	CheckName string `json:"check_name,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Member    string `json:"member,omitempty"`
	JobLog    string `json:"job_log,omitempty"`
	FIFO      bool   `json:"fifo,omitempty"`
	PID       int    `json:"pid,omitempty"`
	Host      string `json:"host,omitempty"`
	// Shell, on opened and joined by a begin --eval, is the shell that runs
	// its code, and on left the parent of end.
	Shell      string  `json:"shell,omitempty"`
	CheckRunID int64   `json:"check_run_id,omitempty"`
	Conclusion string  `json:"conclusion,omitempty"`
	ExitCode   *int    `json:"exit_code,omitempty"`
	DurationS  float64 `json:"duration_s,omitempty"`
	// Error, on collector_stopped, says why the collector couldn't start,
	// or keep or echo all the output, and on create_failed why there is no
	// check run.
	// On document it says why the document can't be read.
	Error string `json:"error,omitempty"`
	// Lost, on document, says Error is why its copy couldn't be kept.
	Lost bool `json:"lost,omitempty"`
	// Format, Source, Dir and File, on document, are its format, where it
	// came from, the directory its relative paths are taken from, and its
	// copy in the session's directory, when one is kept.
	Format string `json:"format,omitempty"`
	Source string `json:"source,omitempty"`
	Dir    string `json:"dir,omitempty"`
	File   string `json:"file,omitempty"`
}

// Journal is the append-only journal in a job's state directory.
type Journal struct {
	Dir string
}

// Path is the journal file's path.
func (j Journal) Path() string { return filepath.Join(j.Dir, journalFile) }

// Append writes rec as one line, with one write() on a file opened with
// O_APPEND, so writers in parallel never interleave their lines.
func (j Journal) Append(rec Record) error {
	if rec.At.IsZero() {
		rec.At = time.Now().UTC()
	}

	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}

	line = append(line, '\n')

	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return err
	}

	f, err := os.OpenFile(j.Path(), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	n, err := f.Write(line)
	closeErr := f.Close()

	switch {
	case err != nil:
		return err
	case n != len(line):
		return fmt.Errorf("short write to %s: %d of %d bytes", j.Path(), n, len(line))
	default:
		return closeErr
	}
}

// Read returns the journal's records in order. A line that doesn't parse,
// as a killed writer can leave, is skipped and reported in the errors. A
// missing journal has no records.
func (j Journal) Read() ([]Record, []error) {
	f, err := os.Open(j.Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, []error{err}
	}

	defer f.Close()

	var (
		records []Record
		errs    []error
	)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for n := 1; sc.Scan(); n++ {
		if len(sc.Bytes()) == 0 {
			continue
		}

		var rec Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			errs = append(errs, fmt.Errorf("%s line %d: %w", j.Path(), n, err))
			continue
		}

		records = append(records, rec)
	}

	if err := sc.Err(); err != nil {
		errs = append(errs, err)
	}

	return records, errs
}

// NewKey returns a random key for a check run's records.
func NewKey() string {
	return rand.Text()
}
