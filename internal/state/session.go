package state

import (
	"cmp"
	"path/filepath"
	"slices"
	"time"
)

const sessionsDir = "sessions"

// Session is a `begin` session, as replaying the journal gives it.
type Session struct {
	Key  string
	Name string
	// CheckName is the check run's name, when it isn't Name.
	CheckName string
	Scope     string
	Opened    time.Time
	// Members is how many `begin`s have no `end` yet.
	Members int
	// ExitCodes are those `end` was given, nil for one that wasn't a number.
	ExitCodes []*int
	Closing   bool
	// EndUnreported says an end couldn't report, with no begin since.
	EndUnreported bool
	CheckRunID    int64
	// CreateFailed says the check run couldn't be created, so there is
	// never a CheckRunID to wait for.
	CreateFailed bool
	Completed    bool
	JobLog       string
	FIFO         bool
	// CollectorPID and CollectorHost are set once begin --fifo has started
	// the collector.
	CollectorPID     int
	CollectorHost    string
	CollectorStopped bool
	// CollectorError says why the collector couldn't start, or keep or
	// echo all the output, empty when it could.
	CollectorError string
	// EvalShells are the shells with a begin --eval not yet ended, and
	// Plain counts the begins without --eval not yet ended.
	EvalShells []string
	Plain      int
	// Redirected are those of EvalShells whose begin had --fifo.
	Redirected []string
	// Documents are the document records of findings, in the order added.
	Documents []Record
}

// Shown is the name of the session's check run.
func (s *Session) Shown() string { return cmp.Or(s.CheckName, s.Name) }

// Open says the session can still be joined, left or written to.
func (s *Session) Open() bool { return !s.Closing }

// Sessions replays records into sessions, in the order they were opened.
func Sessions(records []Record) []*Session {
	byKey := map[string]*Session{}

	var order []*Session

	for _, r := range records {
		if r.Event == EventOpened {
			s := &Session{
				Key: r.Key, Name: r.Name, CheckName: r.CheckName, Scope: r.Scope, Opened: r.At, Members: 1,
				JobLog: r.JobLog, FIFO: r.FIFO,
			}
			s.addShell(r)
			byKey[r.Key] = s
			order = append(order, s)

			continue
		}

		s, ok := byKey[r.Key]
		if !ok {
			continue
		}

		switch r.Event {
		case EventEndUnreported:
			s.EndUnreported = true
		case EventJoined:
			s.EndUnreported = false
			s.Members++
			s.addShell(r)
		case EventLeft:
			s.Members--
			s.ExitCodes = append(s.ExitCodes, r.ExitCode)
			s.end(r.Shell)
		case EventDocument:
			s.Documents = append(s.Documents, r)
		case EventClosing:
			s.Closing = true
		case EventCreated:
			s.CheckRunID = r.CheckRunID
		case EventCreateFailed:
			s.CreateFailed = true
		case EventCompleted:
			s.Completed = true
		case EventCollector:
			s.CollectorPID, s.CollectorHost = r.PID, r.Host
		case EventCollectorStopped:
			s.CollectorStopped = true
			s.CollectorError = r.Error
		}
	}

	return order
}

func (s *Session) addShell(r Record) {
	if r.Shell == "" {
		s.Plain++
	} else {
		s.EvalShells = append(s.EvalShells, r.Shell)
		if r.FIFO {
			s.Redirected = append(s.Redirected, r.Shell)
		}
	}
}

// end pairs an end of the shell's with a begin without --eval while there is
// one, since a shell may run the last command of a subshell in its place,
// which makes that end look like its own.
func (s *Session) end(shell string) {
	if s.Plain > 0 {
		s.Plain--
	} else if i := slices.Index(s.EvalShells, shell); i >= 0 {
		s.EvalShells = slices.Delete(s.EvalShells, i, i+1)
	}
}

// FindOpenInShell returns an open session, of any name and scope, that the
// shell's begin --eval opened or joined, or nil.
func FindOpenInShell(records []Record, shell string) *Session {
	if shell == "" {
		return nil
	}

	for _, s := range Sessions(records) {
		if s.Open() && slices.Contains(s.EvalShells, shell) {
			return s
		}
	}

	return nil
}

// FindOpen returns the newest open session with the name and scope, or nil.
func FindOpen(records []Record, name, scope string) *Session {
	sessions := Sessions(records)
	for _, s := range slices.Backward(sessions) {
		if s.Open() && s.Name == name && s.Scope == scope {
			return s
		}
	}

	return nil
}

// FindOpenElsewhere returns an open session with the name in another scope,
// or nil.
func FindOpenElsewhere(records []Record, name, scope string) *Session {
	for _, s := range Sessions(records) {
		if s.Open() && s.Name == name && s.Scope != scope {
			return s
		}
	}

	return nil
}

// EndedSince says a session of the name, in any scope, had an end that
// couldn't report, or is no longer open and either was opened at or after t or
// isn't completed yet.
func EndedSince(records []Record, name string, t time.Time) bool {
	return slices.ContainsFunc(Sessions(records), func(s *Session) bool {
		return s.Name == name && (s.EndUnreported || !s.Open() && (!s.Completed || !s.Opened.Before(t)))
	})
}

// BeginFailed says a begin of the name, in any scope, couldn't report: it
// couldn't set reporting up, or create the check run.
func BeginFailed(records []Record, name string) bool {
	return slices.ContainsFunc(records, func(r Record) bool { return r.Event == EventUnreported && r.Name == name }) ||
		slices.ContainsFunc(Sessions(records), func(s *Session) bool { return s.CreateFailed && s.Name == name })
}

// SessionDir is the directory for a session's files.
func (j Journal) SessionDir(key string) string {
	return filepath.Join(j.Dir, sessionsDir, key)
}

// SessionFIFO is the path of a session's FIFO for stdout or stderr.
func (j Journal) SessionFIFO(key, stream string) string {
	return filepath.Join(j.SessionDir(key), stream)
}

// FindByKey returns the session with the key, or nil.
func FindByKey(records []Record, key string) *Session {
	for _, s := range Sessions(records) {
		if s.Key == key {
			return s
		}
	}

	return nil
}

// SessionDocument is the path of the copy of a document of findings.
func (j Journal) SessionDocument(key, file string) string {
	return filepath.Join(j.SessionDir(key), "document-"+file)
}

// SessionLog is the path of a session's captured output.
func (j Journal) SessionLog(key string) string {
	return filepath.Join(j.SessionDir(key), "log")
}
