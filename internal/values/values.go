// Package values holds the forms that options and variables take, each
// checked by its UnmarshalText, so one type serves every setting of a form.
package values

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

var (
	repositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	hostPattern       = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)(:\d{1,5})?$`)
	sha1Pattern       = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Pattern     = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}=$`)
	digitsPattern     = regexp.MustCompile(`^\d+$`)
	failTimesPattern  = regexp.MustCompile(`^x([1-9]\d*|\*)$`)
)

// Address is HOST:PORT, with a port from 0 to 65535 and a host that may be
// empty.
type Address string

// UnmarshalText implements encoding.TextUnmarshaler.
func (a *Address) UnmarshalText(text []byte) error {
	_, port, err := net.SplitHostPort(string(text))
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}

	if err != nil {
		return fmt.Errorf("%q: want HOST:PORT, as in 127.0.0.1:0", text)
	}

	*a = Address(text)

	return nil
}

// Repository is OWNER/NAME, or empty for none.
type Repository string

// UnmarshalText implements encoding.TextUnmarshaler.
func (r *Repository) UnmarshalText(text []byte) error {
	if len(text) > 0 && !repositoryPattern.Match(text) {
		return fmt.Errorf("%q isn't OWNER/NAME", text)
	}

	*r = Repository(text)

	return nil
}

// Host is a server's name, with a port if it has one, or empty for none.
type Host string

// UnmarshalText implements encoding.TextUnmarshaler.
func (h *Host) UnmarshalText(text []byte) error {
	if len(text) > 0 && !hostPattern.Match(text) {
		return fmt.Errorf("%q isn't a host, as in github.com: a server's name, with a port if it has one, and no https:// or path", text)
	}

	*h = Host(text)

	return nil
}

// SHA1 is a SHA-1 hash, such as a commit's full name.
type SHA1 string

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *SHA1) UnmarshalText(text []byte) error {
	if !sha1Pattern.Match(text) {
		return fmt.Errorf("%q isn't 40 lowercase hex digits", text)
	}

	*s = SHA1(text)

	return nil
}

// SHA256 is a SHA-256 hash as GitHub shows a key's fingerprint, or empty
// for none.
type SHA256 string

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *SHA256) UnmarshalText(text []byte) error {
	if len(text) > 0 && !sha256Pattern.Match(text) {
		return fmt.Errorf("%q isn't a fingerprint: SHA256: and its base64, with its padding, as GitHub shows it", text)
	}

	*s = SHA256(text)

	return nil
}

// ID is a positive int64, such as an app's id.
type ID int64

// UnmarshalText implements encoding.TextUnmarshaler.
func (i *ID) UnmarshalText(text []byte) error {
	n, err := strconv.ParseInt(string(text), 10, 64)
	if err != nil || n <= 0 || !digitsPattern.Match(text) {
		return fmt.Errorf("%q isn't a whole number from 1", text)
	}

	*i = ID(n)

	return nil
}

// Assignment is VAR=VAL.
type Assignment string

// UnmarshalText implements encoding.TextUnmarshaler.
func (a *Assignment) UnmarshalText(text []byte) error {
	if name, _, ok := strings.Cut(string(text), "="); !ok || name == "" {
		return fmt.Errorf("%q isn't VAR=VAL", text)
	}

	*a = Assignment(text)

	return nil
}

// Failure is the requests `github fake` is to fail: METHOD PATH STATUS
// [xTIMES].
type Failure struct {
	// Method is empty for any.
	Method string
	// Path is as given: below the repository's unless it starts with /.
	Path   string
	Status int
	// Times is how many requests fail, with -1 for all.
	Times int
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (f *Failure) UnmarshalText(text []byte) error {
	parsed, err := parseFailure(string(text))
	if err != nil {
		return fmt.Errorf("%q: %w; want METHOD PATH STATUS [xTIMES], as in 'PATCH check-runs 502 x2'", text, err)
	}

	*f = parsed

	return nil
}

func parseFailure(spec string) (Failure, error) {
	fields := strings.Fields(spec)
	if len(fields) != 3 && len(fields) != 4 {
		return Failure{}, errors.New("wrong number of fields")
	}

	f := Failure{Method: fields[0], Path: fields[1], Times: 1}
	if f.Method == "*" {
		f.Method = ""
	} else if f.Method != strings.ToUpper(f.Method) {
		return Failure{}, errors.New("the method isn't upper case")
	}

	var err error

	f.Status, err = strconv.Atoi(fields[2])
	if err != nil || f.Status < 100 || f.Status > 599 {
		return Failure{}, errors.New("the status isn't an HTTP status")
	}

	if len(fields) == 4 {
		m := failTimesPattern.FindStringSubmatch(fields[3])
		if m == nil {
			return Failure{}, errors.New("the times aren't x and a number, or x*")
		}

		if m[1] == "*" {
			f.Times = -1
		} else if f.Times, err = strconv.Atoi(m[1]); err != nil {
			return Failure{}, errors.New("the times aren't a number")
		}
	}

	return f, nil
}
