package spec

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// DefaultTimeout is how long a command may run before it is killed, so a
// hang fails its test rather than the whole run.
const DefaultTimeout = 30 * time.Second

const pollInterval = 10 * time.Millisecond

// Options configure a command run.
type Options struct {
	Env   Env
	Dir   string
	Stdin string
	// Path is put on PATH ahead of checkmuxer's directory and the system's,
	// for stub commands.
	Path []string
	// Timeout replaces DefaultTimeout.
	Timeout time.Duration
}

// Result is how a command ended.
type Result struct {
	Stdout   string
	Stderr   string
	ExitCode int
	// Signal is the signal that killed the command, or 0, with ExitCode -1.
	Signal syscall.Signal
	// TimedOut says the command, or something holding its output, was
	// still running at the deadline, and was killed.
	TimedOut bool
	// Left lists the processes still in the command's process group at
	// the deadline, to show what kept it running.
	Left string
}

// Process is a started command.
type Process struct {
	t              *testing.T
	cmd            *exec.Cmd
	stdout, stderr lockedBuffer
	timer          *time.Timer
	timedOut       chan struct{}
	left           string
	// exited is closed once the command has ended, with waitErr.
	exited  chan struct{}
	waitErr error
}

// Start starts argv in a session of its own, as a terminal starts its
// shell, with checkmuxer on PATH. The whole session is killed at the
// deadline.
func Start(t *testing.T, opts Options, argv ...string) *Process {
	t.Helper()

	return start(t, opts, nil, argv)
}

// start is Start, with terminal, when given, as the command's stdin and the
// controlling terminal of its session.
func start(t *testing.T, opts Options, terminal *os.File, argv []string) *Process {
	t.Helper()

	p := &Process{t: t, timedOut: make(chan struct{})}

	p.cmd = exec.Command(argv[0], argv[1:]...)
	p.cmd.Dir = opts.Dir
	p.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	p.cmd.Stdin = strings.NewReader(opts.Stdin)
	if terminal != nil {
		p.cmd.Stdin = terminal
		p.cmd.SysProcAttr.Setctty = true
	}
	p.cmd.Stdout = &p.stdout
	p.cmd.Stderr = &p.stderr
	p.cmd.WaitDelay = time.Second
	p.cmd.Env = environ(t, opts)

	if err := p.cmd.Start(); err != nil {
		t.Fatalf("starting %v: %v", argv, err)
	}

	p.exited = make(chan struct{})

	go func() {
		p.waitErr = p.cmd.Wait()
		close(p.exited)
	}()

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}

	p.timer = time.AfterFunc(timeout, func() {
		p.left = groupProcesses(p.cmd.Process.Pid)
		close(p.timedOut)
		p.KillSession()
	})

	t.Cleanup(func() {
		if p.timer.Stop() {
			p.KillSession()
		}
	})

	return p
}

// lockedBuffer is a bytes.Buffer that can be read while the command writes.
type lockedBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	gone bool
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	// Makes exec close the pipe, so the command's next writes fail.
	if b.gone {
		return 0, io.ErrClosedPipe
	}

	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// WaitForStderr waits until the command's stderr matches re, and returns
// the submatches.
func (p *Process) WaitForStderr(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()

	deadline := time.Now().Add(DefaultTimeout)
	for {
		if m := re.FindStringSubmatch(p.stderr.String()); m != nil {
			return m
		}

		if time.Now().After(deadline) {
			t.Fatalf("stderr never matched %s: %s", re, p.stderr.String())
		}

		time.Sleep(pollInterval)
	}
}

// WaitForStderrOrExit waits until the command's stderr matches re, and
// returns the submatches, or until it ends, and returns nil.
func (p *Process) WaitForStderrOrExit(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()

	deadline := time.Now().Add(DefaultTimeout)
	for {
		if m := re.FindStringSubmatch(p.stderr.String()); m != nil {
			return m
		}

		select {
		case <-p.exited:
			return re.FindStringSubmatch(p.stderr.String())
		default:
		}

		if time.Now().After(deadline) {
			t.Fatalf("stderr never matched %s: %s", re, p.stderr.String())
		}

		time.Sleep(pollInterval)
	}
}

// WaitForStdoutOrExit waits until the command's stdout matches re, and
// returns whether it did before the command exited.
func (p *Process) WaitForStdoutOrExit(t *testing.T, re *regexp.Regexp) bool {
	t.Helper()

	deadline := time.Now().Add(DefaultTimeout)
	for {
		if re.MatchString(p.stdout.String()) {
			return true
		}

		select {
		case <-p.exited:
			return re.MatchString(p.stdout.String())
		default:
		}

		if time.Now().After(deadline) {
			t.Fatalf("stdout never matched %s: %s\nstderr: %s", re, p.stdout.String(), p.stderr.String())
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// WaitForStdout waits until the command's stdout matches re, and returns
// the submatches.
func (p *Process) WaitForStdout(t *testing.T, re *regexp.Regexp) []string {
	t.Helper()

	deadline := time.Now().Add(DefaultTimeout)
	for {
		if m := re.FindStringSubmatch(p.stdout.String()); m != nil {
			return m
		}

		if time.Now().After(deadline) {
			t.Fatalf("stdout never matched %s: %s\nstderr: %s", re, p.stdout.String(), p.stderr.String())
		}

		time.Sleep(pollInterval)
	}
}

// Signal sends sig to the started command itself.
func (p *Process) Signal(sig syscall.Signal) error {
	return p.cmd.Process.Signal(sig)
}

// SignalGroup sends sig to the command's process group, as a terminal's
// Ctrl-C does.
func (p *Process) SignalGroup(sig syscall.Signal) error {
	return syscall.Kill(-p.cmd.Process.Pid, sig)
}

// SignalUntilExit sends with send, Signal or SignalGroup, until the command
// ends, for a shell that can drop a signal, as one that lands while it
// handles another, or a SIGQUIT before it has exec'd its command.
func (p *Process) SignalUntilExit(t *testing.T, send func(syscall.Signal) error, sig syscall.Signal) {
	t.Helper()

	deadline := time.Now().Add(DefaultTimeout)
	for time.Now().Before(deadline) {
		// macOS gives EPERM for a group that has exited and isn't reaped yet.
		err := send(sig)
		if err != nil && !errors.Is(err, os.ErrProcessDone) && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
			t.Fatal(err)
		}

		select {
		case <-p.exited:
			return
		case <-time.After(10 * pollInterval):
		}
	}

	t.Fatalf("%v never ended the command", sig)
}

// HangUp closes the terminal the command runs in: its output goes nowhere,
// and its process group gets SIGHUP.
func (p *Process) HangUp() error {
	for _, b := range []*lockedBuffer{&p.stdout, &p.stderr} {
		b.mu.Lock()
		b.gone = true
		b.mu.Unlock()
	}

	return p.SignalGroup(syscall.SIGHUP)
}

// KillSession kills every process in the command's session, as a cancelled
// job's runner does. A session that has ended already is no error.
func (p *Process) KillSession() {
	err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	// macOS gives EPERM for a group whose processes have exited and aren't
	// reaped yet.
	ended := errors.Is(err, syscall.ESRCH) || runtime.GOOS == "darwin" && errors.Is(err, syscall.EPERM)
	if err != nil && !ended {
		p.t.Errorf("killing the session of %v: %v", p.cmd.Args, err)
	}
}

// Wait waits for the command and for its output to close.
func (p *Process) Wait() Result {
	<-p.exited
	err := p.waitErr
	p.timer.Stop()

	res := Result{Stdout: p.stdout.String(), Stderr: p.stderr.String(), ExitCode: p.cmd.ProcessState.ExitCode()}

	if status, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		res.Signal = status.Signal()
	}

	select {
	case <-p.timedOut:
		res.TimedOut = true
		res.Left = p.left
	default:
	}

	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) &&
		!errors.Is(err, io.ErrClosedPipe) && !res.TimedOut {
		res.Stderr += "\n[spec: " + err.Error() + "]"
	}

	return res
}

// Run runs argv as Start does and waits for it.
func Run(t *testing.T, opts Options, argv ...string) Result {
	t.Helper()

	return Start(t, opts, argv...).Wait()
}

// StartIgnoring starts checkmuxer with args as Start does, with SIGHUP and
// SIGINT ignored, as a script's background job under nohup has them.
func StartIgnoring(t *testing.T, opts Options, args ...string) *Process {
	t.Helper()

	return Start(t, opts, append([]string{"sh", "-c", `trap '' HUP INT; exec "$0" "$@"`, binary}, args...)...)
}

// Checkmuxer runs checkmuxer with args.
func Checkmuxer(t *testing.T, opts Options, args ...string) Result {
	t.Helper()

	return Run(t, opts, append([]string{binary}, args...)...)
}

// StartCheckmuxer starts checkmuxer with args, as Start does.
func StartCheckmuxer(t *testing.T, opts Options, args ...string) *Process {
	t.Helper()

	return Start(t, opts, append([]string{binary}, args...)...)
}

// GitHubFake runs `checkmuxer github fake` with args, as Run does.
func GitHubFake(t *testing.T, opts Options, args ...string) Result {
	t.Helper()

	return Run(t, opts, append([]string{binary, githubCmd, "fake"}, args...)...)
}

// StartGitHubFake starts `checkmuxer github fake` with args, as Start does.
func StartGitHubFake(t *testing.T, opts Options, args ...string) *Process {
	t.Helper()

	return Start(t, opts, append([]string{binary, githubCmd, "fake"}, args...)...)
}

// Shell runs script with sh, or with bash outside Linux, where sh can be a
// bash older than checkmuxer supports, as on macOS.
func Shell(t *testing.T, opts Options, script string) Result {
	t.Helper()

	shell := "sh"
	if runtime.GOOS != "linux" {
		shell = "bash"
	}

	return Run(t, opts, shell, "-c", script)
}

func environ(t *testing.T, opts Options) []string {
	t.Helper()

	readSources(t)

	path := append(append([]string{}, opts.Path...), filepath.Dir(binary), os.Getenv("PATH"))
	// TMPDIR is the test's own, so what a command leaves there, such as
	// github fake's default report, goes with it.
	env := Env{"PATH": strings.Join(path, string(os.PathListSeparator)), homeVar: t.TempDir(), "TMPDIR": t.TempDir()}
	if coverDir != "" {
		env["GOCOVERDIR"] = coverDir
	}

	maps.Copy(env, opts.Env)

	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}

	return out
}

// WaitForFile waits until path exists, or fails the test.
func WaitForFile(t *testing.T, path string) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}

		time.Sleep(pollInterval)
	}

	t.Fatalf("%s never appeared", path)
}

// WaitForAFile waits until dir holds a file, or fails the test.
func WaitForAFile(t *testing.T, dir string) {
	t.Helper()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
			return
		}

		time.Sleep(pollInterval)
	}

	t.Fatalf("no file appeared in %s", dir)
}

// groupProcesses lists the processes in process group pgid, one a line,
// as ps shows them.
func groupProcesses(pgid int) string {
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,args=").Output()
	if err != nil {
		return "ps: " + err.Error()
	}

	var left []string

	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) > 2 && f[2] == strconv.Itoa(pgid) {
			left = append(left, strings.TrimSpace(line))
		}
	}

	return strings.Join(left, "\n")
}
