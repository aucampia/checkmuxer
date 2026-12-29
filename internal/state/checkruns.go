package state

import (
	"cmp"
	"time"
)

// CheckRun is one of the job's check runs, from `run` or a `begin` session,
// as replaying the journal gives it.
type CheckRun struct {
	Key        string
	Name       string
	Started    time.Time
	Session    bool
	CheckRunID int64
	Completed  bool
	Conclusion string
	DurationS  float64
}

// CheckRuns replays records into the job's check runs, in the order they
// started.
func CheckRuns(records []Record) []*CheckRun {
	byKey := map[string]*CheckRun{}

	var order []*CheckRun

	for _, r := range records {
		switch r.Event {
		case EventStart, EventOpened:
			cr := &CheckRun{Key: r.Key, Name: cmp.Or(r.CheckName, r.Name), Started: r.At, Session: r.Event == EventOpened}
			byKey[r.Key] = cr
			order = append(order, cr)
		case EventCreated:
			if cr, ok := byKey[r.Key]; ok {
				cr.CheckRunID = r.CheckRunID
			}
		case EventCompleted:
			if cr, ok := byKey[r.Key]; ok {
				cr.Completed, cr.Conclusion, cr.DurationS = true, r.Conclusion, r.DurationS
			}
		}
	}

	return order
}

// Finalized says whether `finalize` has already written the step summary.
func Finalized(records []Record) bool {
	for _, r := range records {
		if r.Event == EventFinalized {
			return true
		}
	}

	return false
}
