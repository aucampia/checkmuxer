// Package integration sets up the integration tests, which run checkmuxer's
// `github app` commands against real GitHub in the test accounts, and drives
// them, with every call to GitHub paced, through gh or not, so a run stays
// well below GitHub's rate limits.
package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/cli"
	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/tests/support/integration/pace"
)

// Pacing, as CONTRIBUTING.md says.
const (
	ghSpacing      = 2 * time.Second
	ghMaxCalls     = 300
	minCoreLeft    = 1000
	commandTimeout = 5 * time.Minute
	// outputWait is how long a command's output is waited for once it is
	// killed.
	outputWait = 10 * time.Second
)

// Accounts are the test accounts, from the CHECKMUXER_TEST_GITHUB_*
// variables.
type Accounts struct {
	UserA, UserB, Org, OrgRepo, UserRepo string
}

// Run is the state of a run of the integration tests.
type Run struct {
	Accounts

	binary, binDir, stateDir string
	tokens                   map[string]string
	skip                     string
	proxy                    *apiProxy
}

// Setup builds checkmuxer and the gh wrapper and checks the rate limits, for
// TestMain. It returns a Run whose tests are all skipped, saying why, unless
// CHECKMUXER_TEST_GITHUB=1 is set.
func Setup() (*Run, func() error, error) {
	r := &Run{tokens: map[string]string{}}
	cleanup := func() error { return nil }

	if os.Getenv("CHECKMUXER_TEST_GITHUB") != "1" {
		r.skip = "CHECKMUXER_TEST_GITHUB isn't 1: run them with task test:integration"

		return r, cleanup, nil
	}

	vars := []struct {
		name string
		to   *string
	}{
		{"CHECKMUXER_TEST_GITHUB_USER_A", &r.UserA},
		{"CHECKMUXER_TEST_GITHUB_USER_B", &r.UserB},
		{"CHECKMUXER_TEST_GITHUB_ORG", &r.Org},
		{"CHECKMUXER_TEST_GITHUB_ORG_REPO", &r.OrgRepo},
		{"CHECKMUXER_TEST_GITHUB_USER_REPO", &r.UserRepo},
	}
	for _, v := range vars {
		if *v.to = os.Getenv(v.name); *v.to == "" {
			return nil, cleanup, fmt.Errorf("%s isn't set; CONTRIBUTING.md says what it names", v.name)
		}
	}

	realGH, err := exec.LookPath("gh")
	if err != nil {
		return nil, cleanup, err
	}

	for _, u := range []string{r.UserA, r.UserB} {
		out, err := exec.Command(realGH, "auth", "token", "-u", u).Output()
		if err != nil {
			return nil, cleanup, fmt.Errorf("gh auth token -u %s: %w", u, err)
		}

		r.tokens[u] = strings.TrimSpace(string(out))
	}

	dir, err := os.MkdirTemp("", "checkmuxer-integration-*")
	if err != nil {
		return nil, cleanup, err
	}

	cleanup = func() error { return os.RemoveAll(dir) }
	r.binDir, r.stateDir = filepath.Join(dir, "bin"), filepath.Join(dir, "state")
	r.binary = filepath.Join(dir, "checkmuxer")

	if err := os.MkdirAll(r.stateDir, 0o700); err != nil {
		return nil, cleanup, err
	}

	root, err := repoRoot()
	if err != nil {
		return nil, cleanup, err
	}

	for out, pkg := range map[string]string{r.binary: ".", filepath.Join(r.binDir, "gh"): "./tests/support/integration/ghpace"} {
		cmd := exec.Command("go", "build", "-o", out, pkg)
		cmd.Dir = root

		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, cleanup, fmt.Errorf("go build %s: %w\n%s", pkg, err, out)
		}
	}

	if err := os.Setenv("CHECKMUXER_IT_GH_REAL", realGH); err != nil {
		return nil, cleanup, err
	}

	if r.proxy, err = startProxy(r.stateDir); err != nil {
		return nil, cleanup, err
	}

	removeDir := cleanup
	cleanup = func() error { return errors.Join(r.proxy.Close(), removeDir()) }

	r.skip = r.checkRateLimits()

	return r, cleanup, nil
}

func repoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("can't find the repository's root")
	}

	return filepath.Abs(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// Start begins a test, skipping it when the run is skipped or an earlier
// call hit a rate limit.
func (r *Run) Start(t *testing.T) {
	t.Helper()

	if r.skip != "" {
		t.Skip(r.skip)
	}

	if data, err := os.ReadFile(filepath.Join(r.stateDir, pace.RateLimitedFile)); err == nil {
		t.Skipf("an earlier call hit GitHub's rate limit: %s", data)
	}
}

// GH runs gh as user, failing the test when it fails.
func (r *Run) GH(t *testing.T, user string, stdin []byte, args ...string) []byte {
	t.Helper()

	out, err := r.gh(user, stdin, args...)
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// TryGH runs gh as user, and returns its error rather than failing.
func (r *Run) TryGH(user string, stdin []byte, args ...string) ([]byte, error) {
	return r.gh(user, stdin, args...)
}

// Undo runs gh as user to undo, at the end of a test, what the test set on
// GitHub, and returns its stdout. Nothing there to undo, a 404, is fine;
// any other failure, a rate limit included, fails the test and names the
// command to run by hand, so nothing is left on GitHub unsaid.
func (r *Run) Undo(t *testing.T, user string, args ...string) ([]byte, bool) {
	t.Helper()

	out, err := r.gh(user, nil, args...)
	if err == nil {
		return out, true
	}

	if !nothingThere(err) {
		t.Errorf("cleanup failed, so run this by hand as %s once it can: gh %s\n%v", user, strings.Join(args, " "), err)
	}

	return nil, false
}

// nothingThere says whether gh failed with a 404, as gh 2.108.0 words it
// for secret delete, variable delete and api.
func nothingThere(err error) bool {
	return strings.Contains(err.Error(), "HTTP 404")
}

// Result is what a checkmuxer run gave.
type Result struct {
	Stdout, Stderr string
	ExitCode       int
}

// World is one test's checkmuxer environment: a data directory, a download
// directory and a working directory of its own.
type World struct {
	r      *Run
	User   string
	Dir    string
	Data   string
	extra  []string
	tmpDir string
}

// World gives a test a checkmuxer environment that runs as user.
func (r *Run) World(t *testing.T, user string) *World {
	t.Helper()

	dir := t.TempDir()

	for _, d := range []string{"data", "downloads", "work"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	return &World{r: r, User: user, Dir: filepath.Join(dir, "work"), Data: filepath.Join(dir, "data"), tmpDir: dir}
}

// checkRateLimits reads each user's rate limit, which doesn't count against
// it, and gives a reason to skip the run when either has too little left.
func (r *Run) checkRateLimits() string {
	for _, u := range []string{r.UserA, r.UserB} {
		var rl struct {
			Resources struct {
				Core struct {
					Remaining int   `json:"remaining"`
					Reset     int64 `json:"reset"`
				} `json:"core"`
			} `json:"resources"`
		}

		out, err := r.gh(u, nil, "api", "rate_limit")
		if err == nil {
			err = json.Unmarshal(out, &rl)
		}

		if err != nil {
			return fmt.Sprintf("reading %s's rate limit: %v", u, err)
		}

		if left := rl.Resources.Core.Remaining; left < minCoreLeft {
			return fmt.Sprintf("%s has %d core requests left, fewer than %d, until %s", u, left, minCoreLeft,
				time.Unix(rl.Resources.Core.Reset, 0).UTC().Format(time.RFC3339))
		}
	}

	return ""
}

func (r *Run) env(user string) []string {
	env := make([]string, 0, len(os.Environ())+8)

	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "GH_TOKEN" || name == "GITHUB_TOKEN" || name == "GH_HOST" || name == "GH_REPO" || name == "BROWSER" ||
			strings.HasPrefix(name, "GITHUB_") || strings.HasPrefix(name, "XDG_") || slices.Contains(cli.CheckVariables(), name) || name == "DBUS_SESSION_BUS_ADDRESS" {
			continue
		}

		env = append(env, kv)
	}

	return append(env,
		"PATH="+r.binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GH_TOKEN="+r.tokens[user],
		"CHECKMUXER_IT_STATE="+r.stateDir,
		"CHECKMUXER_IT_GH_SPACING="+ghSpacing.String(),
		"CHECKMUXER_IT_GH_MAX="+strconv.Itoa(ghMaxCalls),
		// The keyring is never touched.
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent/checkmuxer-integration",
	)
}

// gh runs gh as user through the wrapper and returns its stdout.
func (r *Run) gh(user string, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, filepath.Join(r.binDir, "gh"), args...)
	cmd.Env = r.env(user)
	killGroupOnCancel(cmd)

	var stdout, stderr bytes.Buffer

	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}

	return stdout.Bytes(), nil
}

// With returns w with more environment variables, as NAME=VALUE.
func (w *World) With(kv ...string) *World {
	c := *w
	c.extra = append(append([]string(nil), w.extra...), kv...)

	return &c
}

// InDir returns w running commands in dir.
func (w *World) InDir(dir string) *World {
	c := *w
	c.Dir = dir

	return &c
}

// App runs `checkmuxer github app ARGS`, with --no-browser for the commands
// that take it.
func (w *World) App(t *testing.T, args ...string) Result {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), commandTimeout)
	defer cancel()

	full := append([]string{"github", "app"}, args...)
	if len(args) < 2 || args[0] != "key" || args[1] != "list" {
		full = append(full, "--no-browser")
	}

	cmd := exec.CommandContext(ctx, w.r.binary, full...)
	cmd.Dir = w.Dir
	killGroupOnCancel(cmd)
	cmd.Env = append(append(w.r.env(w.User),
		"XDG_DATA_HOME="+w.Data,
		"GITHUB_API_URL="+w.r.proxy.url,
		"XDG_DOWNLOAD_DIR="+filepath.Join(w.tmpDir, "downloads"),
		"BROWSER=",
	), w.extra...)

	var stdout, stderr bytes.Buffer

	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()

	res := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		res.ExitCode = exitErr.ExitCode()
	} else if err != nil {
		t.Fatalf("checkmuxer %v: %v", args, err)
	}

	t.Logf("checkmuxer github app %s: exit %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), res.ExitCode, res.Stdout, res.Stderr)

	return res
}

// WriteRecord writes the App record.
func (w *World) WriteRecord(t *testing.T, content string) {
	t.Helper()

	path := ghapp.RecordPath(filepath.Join(w.Data, "checkmuxer"))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Clone makes a git repository whose origin is OWNER/NAME on github.com,
// without fetching it.
func Clone(t *testing.T, full string) string {
	t.Helper()

	dir := t.TempDir()

	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/" + full + ".git"}} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	return dir
}

// Key is a new private key, with its fingerprint.
func Key(t *testing.T) *ghapp.Key {
	t.Helper()

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	key, err := ghapp.ParseKey(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}), "")
	if err != nil {
		t.Fatal(err)
	}

	return key
}

// WriteKey writes key to a file of the test's, and returns its path.
func WriteKey(t *testing.T, key *ghapp.Key) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, key.PEM, 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// AppRecord is an App record with one app on github.com, which doesn't exist
// on GitHub, as YAML.
func AppRecord(owner, ownerType, store, keyFile string) string {
	rec := fmt.Sprintf("apps:\n  - server_url: https://github.com\n    owner: %s\n    owner_type: %s\n    id: %d\n    slug: %s\n    client_id: %s\n    key_store: %s\n",
		owner, ownerType, FakeAppID, FakeAppSlug, FakeAppClientID, store)
	if keyFile != "" {
		rec += "    key_file: " + keyFile + "\n"
	}

	return rec + "    keys: []\n"
}

// FakeAppID and the rest name an app that isn't on GitHub, for the
// commands that need one recorded.
const (
	FakeAppID       = 1
	FakeAppSlug     = "checkmuxer-integration-none"
	FakeAppClientID = "Iv23integrationnone"
)

// killGroupOnCancel runs cmd in a process group of its own, which the
// context's end kills whole, the gh that ghpace or checkmuxer started
// included, and bounds the wait for its output after that, since a child
// left running would hold the pipes open.
func killGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = outputWait
}
