package values_test

import (
	"encoding"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/values"
)

func TestFailureSaysWhy(t *testing.T) {
	t.Parallel()

	for spec, want := range map[string]string{
		"GET x":                           "wrong number of fields",
		"get x 500":                       "the method isn't upper case",
		"GET x many":                      "the status isn't",
		"GET x 99":                        "the status isn't",
		"GET x 600":                       "the status isn't",
		"GET x 500 2":                     "the times aren't x",
		"GET x 500 x99999999999999999999": "the times aren't a number",
	} {
		err := new(values.Failure).UnmarshalText([]byte(spec))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", spec, err, want)
		}
	}
}

func TestForms(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		into func() encoding.TextUnmarshaler
		good []string
		bad  []string
	}{
		{
			"address", func() encoding.TextUnmarshaler { return new(values.Address) },
			[]string{"127.0.0.1:0", "[::1]:8080", ":65535", "localhost:1"},
			[]string{"", "127.0.0.1", "::1:8080", "a:65536", "a:-1", "a:+1", "a:http"},
		},
		{
			"repository", func() encoding.TextUnmarshaler { return new(values.Repository) },
			[]string{"", "octo/example", "a.b/c_d-e"},
			[]string{"octo", "octo/", "/x", "a/b/c", "a b/c"},
		},
		{
			"host", func() encoding.TextUnmarshaler { return new(values.Host) },
			[]string{"", "github.com", "ghe.example:8443", "[::1]:80"},
			[]string{"https://github.com", "github.com/x", "a b", "a:x"},
		},
		{
			"sha1", func() encoding.TextUnmarshaler { return new(values.SHA1) },
			[]string{"0123456789abcdef0123456789abcdef01234567"},
			[]string{"", "abc123", "0123456789ABCDEF0123456789abcdef01234567"},
		},
		{
			"sha256", func() encoding.TextUnmarshaler { return new(values.SHA256) },
			[]string{"", "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="},
			[]string{"SHA256:abc", "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=", "SHA256:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU"},
		},
		{
			"id", func() encoding.TextUnmarshaler { return new(values.ID) },
			[]string{"1", "9223372036854775807"},
			[]string{"", "0", "-1", "+1", "9223372036854775808", "1.5"},
		},
		{
			"assignment", func() encoding.TextUnmarshaler { return new(values.Assignment) },
			[]string{"A=", "A=b=c"},
			[]string{"", "A", "=b"},
		},
		{
			"failure", func() encoding.TextUnmarshaler { return new(values.Failure) },
			[]string{"PATCH check-runs 502", "* /x 429 x2", "GET x 500 x*"},
			[]string{"", "PATCH check-runs", "patch x 500", "GET x 99", "GET x 500 2", "GET x 500 x99999999999999999999"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, v := range tt.good {
				if err := tt.into().UnmarshalText([]byte(v)); err != nil {
					t.Errorf("%q: %v", v, err)
				}
			}

			for _, v := range tt.bad {
				if tt.into().UnmarshalText([]byte(v)) == nil {
					t.Errorf("%q: accepted", v)
				}
			}
		})
	}
}

func TestEscapeNamespace(t *testing.T) {
	t.Parallel()

	for namespace, want := range map[string]string{
		"linux/py3.12": "linux%2Fpy3.12",
		"..":           "%2E.",
		"Az_09-. é":    "Az_09-.%20%C3%A9",
		"{`@[:":        "%7B%60%40%5B%3A",
	} {
		if got := values.EscapeNamespace(namespace); got != want {
			t.Errorf("EscapeNamespace(%q) = %q, want %q", namespace, got, want)
		}
	}
}
