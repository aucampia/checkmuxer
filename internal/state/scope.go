package state

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Scope tells apart sessions of the same name begun in different
// terminals, as docs/state.md describes.
type Scope struct {
	// Override is CHECKMUXER_SCOPE, which replaces the session id.
	Override string
	SID      int
	// Start is the session leader's start time, empty when it can't be read.
	Start string
	Host  string
}

// CurrentScope is the calling process's scope.
func CurrentScope(override string) Scope {
	host := Hostname()
	if override != "" {
		return Scope{Override: override, Host: host}
	}

	sid, err := unix.Getsid(0)
	if err != nil {
		return Scope{Host: host}
	}

	start, err := processStart(sid)
	if err != nil {
		start = ""
	}

	return Scope{SID: sid, Start: start, Host: host}
}

// String is the scope as the journal records it.
func (s Scope) String() string {
	if s.Override != "" {
		return "env:" + s.Override + "@" + s.Host
	}

	return fmt.Sprintf("sid:%d:%s@%s", s.SID, s.Start, s.Host)
}

// ParseScope reads a scope back from the journal.
func ParseScope(v string) (Scope, bool) {
	before, after, ok0 := strings.CutLast(v, "@")
	if !ok0 {
		return Scope{}, false
	}

	body, host := before, after

	if override, ok := strings.CutPrefix(body, "env:"); ok {
		return Scope{Override: override, Host: host}, true
	}

	rest, ok := strings.CutPrefix(body, "sid:")
	if !ok {
		return Scope{}, false
	}

	sidText, start, ok := strings.Cut(rest, ":")
	if !ok {
		return Scope{}, false
	}

	sid, err := strconv.Atoi(sidText)
	if err != nil {
		return Scope{}, false
	}

	return Scope{SID: sid, Start: start, Host: host}, true
}

// Stale says the scope's session leader, on this host, no longer runs with
// the start time recorded. A scope from CHECKMUXER_SCOPE, from another host,
// or whose start time couldn't be read is never stale, since that can't be
// told.
func (s Scope) Stale() bool {
	if s.Override != "" || !OnThisHost(s.Host) || s.Start == "" || s.SID <= 0 {
		return false
	}

	start, err := processStart(s.SID)

	return err != nil || start != s.Start
}

// Hostname is this computer's name, or empty when it can't be read.
func Hostname() string {
	host, err := os.Hostname()
	if err != nil {
		return ""
	}

	return host
}

// OnThisHost says host is this computer's name. An empty name, recorded
// when it couldn't be read, is never this host, nor is any name while this
// computer's can't be read: two computers without one would otherwise take
// each other's processes for their own.
func OnThisHost(host string) bool {
	this := Hostname()

	return this != "" && host == this
}
