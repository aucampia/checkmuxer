package state_test

import (
	"os"
	"testing"

	"github.com/aucampia/checkmuxer/internal/state"
)

func TestSessionsReplay(t *testing.T) {
	t.Parallel()

	zero, one := 0, 1
	recs := []state.Record{
		{Event: state.EventOpened, Key: "a", Name: "lint", Scope: "s1"},
		{Event: state.EventJoined, Key: "a"},
		{Event: state.EventCreated, Key: "a", CheckRunID: 9},
		{Event: state.EventOpened, Key: "b", Name: "lint", Scope: "s2"},
		{Event: state.EventLeft, Key: "a", ExitCode: &zero},
		{Event: state.EventLeft, Key: "a", ExitCode: &one},
		{Event: state.EventClosing, Key: "a"},
		{Event: state.EventLeft, Key: "unknown"},
	}

	sessions := state.Sessions(recs)
	if len(sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(sessions))
	}

	a := sessions[0]
	if a.Members != 0 || !a.Closing || a.CheckRunID != 9 || len(a.ExitCodes) != 2 {
		t.Errorf("session a = %+v", a)
	}

	if s := state.FindOpen(recs, "lint", "s1"); s != nil {
		t.Errorf("closing session found open: %+v", s)
	}

	if s := state.FindOpen(recs, "lint", "s2"); s == nil || s.Key != "b" {
		t.Errorf("FindOpen(s2) = %+v", s)
	}

	if s := state.FindOpenElsewhere(recs, "lint", "s1"); s == nil || s.Key != "b" {
		t.Errorf("FindOpenElsewhere(s1) = %+v", s)
	}
}

func TestSessionsReplayTheCollectorsError(t *testing.T) {
	t.Parallel()

	sessions := state.Sessions([]state.Record{
		{Event: state.EventOpened, Key: "a", Name: "lint", FIFO: true},
		{Event: state.EventCollector, Key: "a", PID: 7},
		{Event: state.EventCollectorStopped, Key: "a", Error: "write log: no space left on device"},
	})

	if a := sessions[0]; !a.CollectorStopped || a.CollectorError != "write log: no space left on device" {
		t.Errorf("session a = %+v", a)
	}
}

func TestScopeRoundTrips(t *testing.T) {
	t.Parallel()

	for _, s := range []state.Scope{
		state.CurrentScope(""),
		state.CurrentScope("deploy@prod:1"),
		{SID: 5, Host: "box"},
	} {
		got, ok := state.ParseScope(s.String())
		if !ok || got != s {
			t.Errorf("ParseScope(%q) = %+v, %v, want %+v", s.String(), got, ok, s)
		}
	}

	for _, bad := range []string{"", "sid:x:1@h", "sid:1@h", "pid:1:2@h"} {
		if _, ok := state.ParseScope(bad); ok {
			t.Errorf("ParseScope(%q) parsed", bad)
		}
	}
}

func TestScopeStale(t *testing.T) {
	t.Parallel()

	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	current := state.CurrentScope("")

	if current.Start == "" {
		t.Skip("the session leader's start time can't be read here")
	}

	tests := []struct {
		name  string
		scope state.Scope
		want  bool
	}{
		{"current session", current, false},
		{"leader restarted", state.Scope{SID: current.SID, Start: current.Start + "0", Host: host}, true},
		{"leader gone", state.Scope{SID: 1 << 22, Start: "1", Host: host}, true},
		{"another host", state.Scope{SID: 1 << 22, Start: "1", Host: host + "-other"}, false},
		{"host unknown", state.Scope{SID: 1 << 22, Start: "1"}, false},
		{"CHECKMUXER_SCOPE", state.Scope{Override: "x", Host: host}, false},
		{"start unknown", state.Scope{SID: 1 << 22, Host: host}, false},
	}
	for _, tt := range tests {
		if got := tt.scope.Stale(); got != tt.want {
			t.Errorf("%s: Stale() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestLockExcludes(t *testing.T) {
	t.Parallel()

	j := state.Journal{Dir: t.TempDir()}

	unlock, err := j.Lock()
	if err != nil {
		t.Fatal(err)
	}

	got := make(chan struct{})

	go func() {
		u, err := j.Lock()
		if err == nil {
			err = u()
		}

		if err != nil {
			t.Error(err)
		}

		close(got)
	}()

	select {
	case <-got:
		t.Fatal("a second lock was taken while the first was held")
	default:
	}

	if err := unlock(); err != nil {
		t.Fatal(err)
	}

	<-got
}
