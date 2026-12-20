package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

// ghCmd is one gh command: its arguments, and the key it reads on stdin.
type ghCmd struct {
	args []string
	key  *ghapp.Key
}

func gh(args ...string) ghCmd { return ghCmd{args: append([]string{"gh"}, args...)} }

// String is the command as a copyable command line, with the key named by
// fingerprint, never by path or value.
func (c ghCmd) String(host string) string {
	words := make([]string, 0, len(c.args)+1)
	if host != defaultHost {
		words = append(words, "GH_HOST="+shellWord(host))
	}

	for _, a := range c.args {
		words = append(words, shellWord(a))
	}

	s := strings.Join(words, " ")
	if c.key != nil {
		s += " " + c.key.OnStdin()
	}

	return s
}

// withKey has the command read key on stdin.
func (c ghCmd) withKey(key *ghapp.Key) ghCmd {
	c.key = key

	return c
}

// ghError is a gh command that failed, with what it said.
type ghError struct {
	cmd    string
	stderr string
	status int
}

func (e *ghError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = "failed"
	}

	return e.cmd + ": " + msg
}

// httpStatus finds GitHub's status in gh's errors, which gh api words as
// "MESSAGE (HTTP 403)", and secret and variable as "HTTP 403: MESSAGE (URL)".
var httpStatus = regexp.MustCompile(`\bHTTP (\d{3})\b`)

// isStatus says whether err is a call GitHub answered with status.
func isStatus(err error, status int) bool {
	var ge *ghError

	return errors.As(err, &ge) && ge.status == status || github.Status(err) == status
}

func isNotFound(err error) bool { return isStatus(err, 404) }

// needsAdminOrg says whether err is GitHub refusing a call for want of the
// admin:org scope.
func needsAdminOrg(err error) bool {
	var ge *ghError

	return errors.As(err, &ge) && strings.Contains(ge.stderr, "admin:org") || github.NeedsScope(err, "admin:org")
}

// ghRunner runs gh against one host, one command at a time.
type ghRunner struct {
	host    string
	environ []string
	// limits gets the rate limit a command hits, and refuses every command
	// after it.
	limits *github.RateLimits
	// trace gets the commands that only read, and what they print, with
	// --verbose; nil otherwise.
	trace func(line string)
}

func (g *ghRunner) run(ctx context.Context, c ghCmd) ([]byte, error) {
	if err := g.limits.Err(); err != nil {
		return nil, err
	}

	cmd := exec.CommandContext(ctx, c.args[0], c.args[1:]...)
	cmd.Env = append(append([]string{}, g.environ...), "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_NO_UPDATE_NOTIFIER=1")
	if g.host != "" {
		cmd.Env = append(cmd.Env, "GH_HOST="+g.host)
	}

	if c.key != nil {
		cmd.Stdin = bytes.NewReader(c.key.PEM)
	}

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}

	ge := &ghError{cmd: c.String(g.host), stderr: stderr.String()}
	if m := httpStatus.FindStringSubmatch(ge.stderr); m != nil {
		if status, err := strconv.Atoi(m[1]); err == nil {
			ge.status = status
		}
	}

	if _, ok := errors.AsType[*exec.ExitError](err); !ok {
		ge.stderr = err.Error()
	}

	if rateLimitedGH(ge) {
		return nil, g.limits.Report(&github.RateLimitError{Call: ge.cmd})
	}

	return nil, ge
}

// rateLimitedGH says whether gh failed on a rate limit: a 429, or a 403
// that names one.
func rateLimitedGH(e *ghError) bool {
	return e.status == 429 || (e.status == 403 && strings.Contains(strings.ToLower(e.stderr), "rate limit"))
}

// read runs a command that only reads, traced with --verbose.
func (g *ghRunner) read(ctx context.Context, c ghCmd) ([]byte, error) {
	out, err := g.run(ctx, c)
	if g.trace != nil {
		g.trace("$ " + c.String(g.host))

		if err != nil {
			g.trace("  " + strings.ReplaceAll(strings.TrimSpace(err.Error()), "\n", "\n  "))
		} else if s := strings.TrimSpace(string(out)); s != "" {
			g.trace("  " + strings.ReplaceAll(s, "\n", "\n  "))
		}
	}

	return out, err
}

// echoer prints the commands that change something, before they run.
type echoer struct {
	w     io.Writer
	paint func(string) string
}

func (e echoer) line(s string) { fmt.Fprintf(e.w, "  %s\n", e.paint("$ "+s)) }

// ghToken is gh's token for a host, as gh auth token gives it: the token gh
// itself calls GitHub with, GH_TOKEN and GH_ENTERPRISE_TOKEN included. It is
// read once, and again after GitHub refuses it, since gh may have refreshed
// it meanwhile.
type ghToken struct {
	gh   *ghRunner
	host string

	mu    sync.Mutex
	token string
}

func (t *ghToken) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.token == "" {
		return t.read(ctx)
	}

	return t.token, nil
}

func (t *ghToken) Renew(ctx context.Context, refused string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.token != refused {
		return t.token, nil
	}

	return t.read(ctx)
}

// read runs gh auth token, never traced, since it prints the token. It runs
// apart from the call's deadline and cancellation, which would kill gh: gh
// may be refreshing the token, which revokes the old one, and holds off
// SIGINT and SIGTERM until it has saved the new one, within its own timeouts,
// but can't hold off a kill. Ctrl-C still reaches it from the terminal.
func (t *ghToken) read(ctx context.Context) (string, error) {
	out, err := t.gh.run(context.WithoutCancel(ctx), gh("auth", "token", "--hostname", t.host))
	if err != nil {
		return "", err
	}

	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gh auth token --hostname %s gave no token", t.host)
	}

	t.token = token

	return token, nil
}
