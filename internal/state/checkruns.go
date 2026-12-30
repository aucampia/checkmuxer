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
	// Summarised says `finalize` has written a step summary since the check
	// run started, so it isn't in another: a job before this one in the same
	// state directory may have left it.
	Summarised bool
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
		case EventFinalized:
			for _, cr := range order {
				cr.Summarised = true
			}
		}
	}

	return order
}
