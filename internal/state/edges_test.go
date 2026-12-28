package state_test

import (
	"errors"
	"os"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/state"
)

func TestCheckRunsSkipsRecordsOfUnknownKeys(t *testing.T) {
	t.Parallel()

	runs := state.CheckRuns([]state.Record{
		{Event: state.EventStart, Key: "a", Name: "lint"},
		{Event: state.EventCreated, Key: "lost", CheckRunID: 1},
		{Event: state.EventCompleted, Key: "lost", Conclusion: "failure"},
	})
	if len(runs) != 1 || runs[0].CheckRunID != 0 || runs[0].Completed {
		t.Errorf("runs = %+v", runs)
	}
}

func TestSessionLookups(t *testing.T) {
	t.Parallel()

	recs := []state.Record{
		{Event: state.EventOpened, Key: "a", Name: "lint", Scope: "s1"},
		{Event: state.EventStart, Key: "a"},
	}

	if got := state.Sessions(recs); len(got) != 1 || got[0].Members != 1 || got[0].Closing {
		t.Errorf("sessions = %+v", got)
	}

	if s := state.FindOpenElsewhere(recs, "lint", "s1"); s != nil {
		t.Errorf("the session in this scope is elsewhere: %+v", s)
	}

	if s := state.FindOpenElsewhere(recs, "test", "s2"); s != nil {
		t.Errorf("found a session of another name: %+v", s)
	}

	if s := state.FindByKey(nil, "a"); s != nil {
		t.Errorf("found a session in no records: %+v", s)
	}
}

func TestReadSkipsBlankLines(t *testing.T) {
	t.Parallel()

	j := state.Journal{Dir: t.TempDir()}

	for _, tt := range []struct {
		content string
		want    int
	}{
		{"", 0},
		{"\n{\"event\":\"start\",\"key\":\"k\"}\n\n", 1},
	} {
		if err := os.WriteFile(j.Path(), []byte(tt.content), 0o600); err != nil {
			t.Fatal(err)
		}

		if recs, errs := j.Read(); len(recs) != tt.want || len(errs) != 0 {
			t.Errorf("Read of %q = %+v, %v", tt.content, recs, errs)
		}
	}
}

func TestReadReportsAJournalItCantRead(t *testing.T) {
	t.Parallel()

	// A directory opens but can't be read; under a file, nothing opens.
	dir := state.Journal{Dir: t.TempDir()}
	if err := os.Mkdir(dir.Path(), 0o700); err != nil {
		t.Fatal(err)
	}

	file := t.TempDir() + "/file"
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, j := range []state.Journal{dir, {Dir: file}} {
		if recs, errs := j.Read(); len(recs) != 0 || len(errs) != 1 {
			t.Errorf("Read of %s = %+v, %v", j.Dir, recs, errs)
		}
	}
}

func TestAppendReportsAFullDisk(t *testing.T) {
	t.Parallel()

	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("no /dev/full")
	}

	j := state.Journal{Dir: t.TempDir()}
	if err := os.Symlink("/dev/full", j.Path()); err != nil {
		t.Fatal(err)
	}

	if err := j.Append(state.Record{Event: state.EventStart, Key: "k"}); !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("Append to a full disk = %v", err)
	}
}

func TestScopeWithoutASessionLeaderIsNeverStale(t *testing.T) {
	t.Parallel()

	if (state.Scope{Start: "1", Host: state.Hostname()}).Stale() {
		t.Error("stale")
	}
}
