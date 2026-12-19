package state_test

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/aucampia/checkmuxer/internal/state"
)

func TestAppendAndRead(t *testing.T) {
	t.Parallel()

	j := state.Journal{Dir: t.TempDir() + "/job"}

	if recs, errs := j.Read(); len(recs) != 0 || len(errs) != 0 {
		t.Fatalf("empty journal read = %v, %v", recs, errs)
	}

	code := 3
	for _, rec := range []state.Record{
		{Event: state.EventStart, Key: "k", Name: "lint"},
		{Event: state.EventCreated, Key: "k", CheckRunID: 7},
		{Event: state.EventCompleted, Key: "k", CheckRunID: 7, Conclusion: "failure", ExitCode: &code},
	} {
		if err := j.Append(rec); err != nil {
			t.Fatal(err)
		}
	}

	recs, errs := j.Read()
	if len(errs) != 0 || len(recs) != 3 {
		t.Fatalf("read = %v, %v", recs, errs)
	}

	if recs[2].ExitCode == nil || *recs[2].ExitCode != 3 || recs[1].CheckRunID != 7 || recs[0].At.IsZero() {
		t.Errorf("records = %+v", recs)
	}
}

func TestParallelAppendsDontInterleave(t *testing.T) {
	t.Parallel()

	j := state.Journal{Dir: t.TempDir()}
	long := strings.Repeat("n", 8000)

	var wg sync.WaitGroup

	for i := range 64 {
		wg.Go(func() {
			for k := range 10 {
				if err := j.Append(state.Record{Event: state.EventStart, Key: fmt.Sprint(i, "-", k), Name: long}); err != nil {
					t.Error(err)
				}
			}
		})
	}

	wg.Wait()

	recs, errs := j.Read()
	if len(errs) != 0 || len(recs) != 640 {
		t.Errorf("read %d records with errors %v, want 640 and none", len(recs), errs)
	}
}

func TestMalformedLinesAreSkipped(t *testing.T) {
	t.Parallel()

	j := state.Journal{Dir: t.TempDir()}
	if err := j.Append(state.Record{Event: state.EventStart, Key: "a"}); err != nil {
		t.Fatal(err)
	}

	f, err := os.OpenFile(j.Path(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.WriteString("{\"event\":\"sta\n"); err != nil {
		t.Fatal(err)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if err := j.Append(state.Record{Event: state.EventStart, Key: "b"}); err != nil {
		t.Fatal(err)
	}

	recs, errs := j.Read()
	if len(recs) != 2 || len(errs) != 1 {
		t.Errorf("read %d records and %d errors, want 2 and 1", len(recs), len(errs))
	}
}

func TestKeysAreUnique(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}

	for range 1000 {
		k := state.NewKey()
		if seen[k] {
			t.Fatalf("duplicate key %s", k)
		}

		seen[k] = true
	}
}
