package state

import (
	"path/filepath"
	"slices"
	"time"
)

const sessionsDir = "sessions"

// Session is a `begin` session, as replaying the journal gives it.
type Session struct {
	Key    string
	Name   string
	Scope  string
	Opened time.Time
	// Members is how many `begin`s have no `end` yet.
	Members int
	// ExitCodes are those `end` was given, nil for one that wasn't a number.
	ExitCodes  []*int
	Closing    bool
	CheckRunID int64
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
	// EvalShells and PlainShells are the shells with a begin, with and
	// without --eval, that has had no end of its own yet.
	EvalShells  []string
	PlainShells []string
}

// Open says the session can still be joined, left or written to.
func (s *Session) Open() bool { return !s.Closing }

// Sessions replays records into sessions, in the order they were opened.
func Sessions(records []Record) []*Session {
	byKey := map[string]*Session{}

	var order []*Session

	for _, r := range records {
		if r.Event == EventOpened {
			s := &Session{
				Key: r.Key, Name: r.Name, Scope: r.Scope, Opened: r.At, Members: 1,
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
		case EventJoined:
			s.Members++
			s.addShell(r)
		case EventLeft:
			s.Members--
			s.ExitCodes = append(s.ExitCodes, r.ExitCode)
			s.removeShell(r.Shell)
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
	switch {
	case r.Shell == "":
	case r.Eval:
		s.EvalShells = append(s.EvalShells, r.Shell)
	default:
		s.PlainShells = append(s.PlainShells, r.Shell)
	}
}

// removeShell takes an end of the shell's as pairing with a begin without
// --eval while it has one, since the --eval one's comes from its trap.
func (s *Session) removeShell(shell string) {
	if i := slices.Index(s.PlainShells, shell); i >= 0 {
		s.PlainShells = slices.Delete(s.PlainShells, i, i+1)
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

// SessionLog is the path of a session's captured output.
func (j Journal) SessionLog(key string) string {
	return filepath.Join(j.SessionDir(key), "log")
}
