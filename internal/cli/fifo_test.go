package cli

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// TestMain lets startCollector run this test binary as the collector, as
// it runs checkmuxer, and builds the checkmuxer the command tests run.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "collect" {
		os.Exit(Main(os.Args[1:], Env{Stdout: os.Stdout, Stderr: os.Stderr, Lookup: os.LookupEnv, Environ: os.Environ}))
	}

	cleanup, err := spec.Build()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	code := m.Run()

	if err := cleanup(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = max(code, 1)
	}

	os.Exit(code)
}

func TestACollectorThatCantOpenItsLogIsNeverHandedOut(t *testing.T) {
	t.Parallel()

	journal := state.Journal{Dir: t.TempDir()}
	opened := &state.Record{Event: state.EventOpened, Key: "k", Name: "build", FIFO: true, JobLog: state.JobLogAtEnd}

	if err := journal.Append(*opened); err != nil {
		t.Fatal(err)
	}

	// A directory where the log goes, which the collector can't open for
	// writing.
	if err := os.MkdirAll(journal.SessionLog(opened.Key), 0o700); err != nil {
		t.Fatal(err)
	}

	var warnings bytes.Buffer

	sc := &sessionContext{journal: journal, log: logger{w: &warnings}, name: opened.Name}

	err := sc.startCollector(&Env{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}, opened, false)
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("err = %v, want the collector's reason it couldn't open the log", err)
	}

	records, errs := journal.Read()
	if len(errs) > 0 {
		t.Fatal(errs)
	}

	for _, r := range records {
		if r.Event == state.EventCollector {
			t.Errorf("recorded the collector, pid %d, which couldn't start", r.PID)
		}
	}

	s := state.FindByKey(records, opened.Key)
	if s == nil || collectorRunning(s) {
		t.Fatalf("session %+v has a running collector, so fifo would name a FIFO no one reads", s)
	}

	// Else a joining begin and end wait for a collector that never comes.
	if !s.CollectorStopped || !strings.Contains(s.CollectorError, "is a directory") {
		t.Errorf("collector stopped %v, with %q; want stopped, with why", s.CollectorStopped, s.CollectorError)
	}

	stopped := 0

	for _, r := range records {
		if r.Event == state.EventCollectorStopped {
			stopped++
		}
	}

	if stopped != 1 {
		t.Errorf("%d collector_stopped records, want 1", stopped)
	}

	if warnings.Len() > 0 {
		t.Errorf("warned: %s", warnings.String())
	}
}

func TestAwaitReadyTakesACollectorThatSaysNothingAsFailed(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if err := awaitReady(r); err == nil {
		t.Error("ready, from a collector that exited without a word")
	}
}

// TestStopCollectorStoppedBeforeExit is the collector recording
// collector_stopped and exiting between end's read of the journal and its
// check that the collector is gone.
func TestStopCollectorStoppedBeforeExit(t *testing.T) {
	t.Parallel()

	journal := state.Journal{Dir: t.TempDir()}
	for _, r := range []state.Record{
		{Event: state.EventOpened, Key: "a", Name: "lint", FIFO: true},
		{Event: state.EventCollector, Key: "a", PID: 1, Host: "elsewhere"},
	} {
		if err := journal.Append(r); err != nil {
			t.Fatal(err)
		}
	}

	var stderr bytes.Buffer

	stopped := false
	sc := &sessionContext{
		log:     logger{w: &stderr, actions: true},
		journal: journal,
		name:    "lint",
		alive: func(*state.Session) bool {
			if !stopped {
				stopped = true

				err := journal.Append(state.Record{
					Event: state.EventCollectorStopped, Key: "a", Error: "write log: no space left on device",
				})
				if err != nil {
					t.Fatal(err)
				}
			}

			return false
		},
	}

	s := state.FindByKey(sc.read(), "a")
	sc.stopCollector(s)

	got := stderr.String()
	if strings.Contains(got, "without recording") {
		t.Errorf("warned that nothing was recorded:\n%s", got)
	}

	if !strings.Contains(got, "write log: no space left on device") {
		t.Errorf("dropped the collector's error:\n%s", got)
	}
}
