package cli

import (
	"net/http"

	"github.com/aucampia/checkmuxer/internal/github"
)

// presence is what a read tells about whether something is there. Its zero
// value is unknown, so a read nobody filled in is never taken for "no".
type presence int

const (
	unknown presence = iota
	present
	absent
)

// reading is what a read of GitHub or the key store told: value when the
// state is present, and why when it is unknown, or absent with an error.
// Switch on state, so exhaustive fails a caller that leaves one out.
type reading[T any] struct {
	state presence
	value T
	why   error
}

func found[T any](value T) reading[T] { return reading[T]{state: present, value: value} }

func missing[T any]() reading[T] { return reading[T]{state: absent} }

func unread[T any](why error) reading[T] { return reading[T]{why: why} }

// failed is the reading of a call that failed with err: absent for a 404,
// which every call read this way documents as "not there", and unknown for
// anything else. It is the one place a 404 is read.
func failed[T any](err error) reading[T] {
	r := unread[T](err)
	if github.Status(err) == http.StatusNotFound {
		r.state = absent
	}

	return r
}

// readingOf is value, or what the call's failure err tells.
func readingOf[T any](value T, err error) reading[T] {
	if err != nil {
		return failed[T](err)
	}

	return found(value)
}
