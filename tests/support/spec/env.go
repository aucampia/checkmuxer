package spec

import (
	"maps"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

// Token is the token the fake GitHub API accepts.
const Token = "ghs_spec"

// HeadSHA is the head sha the Actions environment gives.
const HeadSHA = "0123456789abcdef0123456789abcdef01234567"

// Fake starts the fake GitHub API, accepting Token.
func Fake(t *testing.T) *githubfake.Server {
	t.Helper()

	return githubfaketest.New(t, githubfake.Config{Token: Token})
}

const (
	homeVar     = "HOME"
	stateDirVar = "CHECKMUXER_STATE_DIR"
)

// Env is the environment a command runs with. PATH and HOME are added
// unless it sets them.
type Env map[string]string

// ActionsEnv is a GitHub Actions environment that reports to fake, with a
// state directory and HOME of the test's own.
func ActionsEnv(t *testing.T, fake *githubfake.Server) Env {
	t.Helper()

	return Env{
		"GITHUB_ACTIONS":      "true",
		"GITHUB_API_URL":      fake.URL(),
		"GITHUB_SERVER_URL":   "https://github.example",
		"GITHUB_REPOSITORY":   "octo/repo",
		"GITHUB_RUN_ID":       "42",
		"GITHUB_RUN_ATTEMPT":  "1",
		"GITHUB_JOB":          "validate",
		"GITHUB_REF":          "refs/pull/7/merge",
		"GITHUB_TOKEN":        Token,
		"CHECKMUXER_HEAD_SHA": HeadSHA,
		stateDirVar:           t.TempDir(),
		homeVar:               t.TempDir(),
	}
}

// LocalEnv is an environment outside GitHub Actions, with a state directory
// and HOME of the test's own.
func LocalEnv(t *testing.T) Env {
	t.Helper()

	return Env{stateDirVar: t.TempDir(), homeVar: t.TempDir()}
}

// ParseExports reads the `export NAME=VALUE` lines of a shell script, as
// `checkmuxer github fake serve` writes them, into an Env.
func ParseExports(script string) Env {
	env := Env{}

	for line := range strings.SplitSeq(script, "\n") {
		if name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "="); ok && strings.HasPrefix(line, "export ") {
			env[name] = value
		}
	}

	return env
}

// With returns a copy of e with kv set, in pairs of name and value.
func (e Env) With(kv ...string) Env {
	out := maps.Clone(e)
	if out == nil {
		out = Env{}
	}

	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}

	return out
}
