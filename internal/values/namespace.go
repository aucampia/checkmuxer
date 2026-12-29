package values

import (
	"fmt"
	"strings"
	"unicode"
)

// Namespace keeps one job's checks apart from others of the same names, or
// is empty for none. Given tells an empty one from none given. kong can't
// decode into a pointer to a TextUnmarshaler, hence the struct.
type Namespace struct {
	Value string
	Given bool
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (n *Namespace) UnmarshalText(text []byte) error {
	if err := noControl(string(text)); err != nil {
		return err
	}

	*n = Namespace{Value: string(text), Given: true}

	return nil
}

// Separator goes between a namespace and a check's name.
type Separator struct {
	Value string
	Given bool
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *Separator) UnmarshalText(text []byte) error {
	if err := noControl(string(text)); err != nil {
		return err
	}

	*s = Separator{Value: string(text), Given: true}

	return nil
}

func noControl(s string) error {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return fmt.Errorf("%q has a newline or other control character", s)
	}

	return nil
}

// Trimmed is n without the spaces and separators at its ends.
func (n Namespace) Trimmed(separator string) string {
	s := n.Value

	for {
		t := strings.TrimSpace(s)
		for _, sep := range []string{separator, strings.TrimSpace(separator)} {
			t = strings.TrimSuffix(strings.TrimPrefix(t, sep), sep)
		}

		if t == s {
			return s
		}

		s = t
	}
}

// EscapeNamespace is a namespace as a file name: every byte outside
// [A-Za-z0-9._-], and a leading dot, percent-encoded.
func EscapeNamespace(namespace string) string {
	var b strings.Builder

	for i := range len(namespace) {
		switch c := namespace[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.' && i > 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}

	return b.String()
}
