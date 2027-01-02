//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
)

const (
	// The public relay's host key, as upterm publishes it in
	// etc/known_hosts/uptermd.upterm.dev.
	relayKnownHosts = "@cert-authority uptermd.upterm.dev ssh-ed25519 " +
		"AAAAC3NzaC1lZDI1NTE5AAAAICiecex8Dq718eSe1CCLgLvDmI7AagvCtax7brPFWkh4\n"
	// Where the workflow builds this command on the runner; the runner's shell
	// expands it.
	remoteCommand = `"$HOME/macshell/bin/macshell"`
	// lostCopy is what supervise says when the Mac can't apply what was sent.
	lostCopy    = "macshell: the Mac can't apply the changes"
	statusLost  = 125
	statusNoSSH = 255
	// silenced is what supervise says when it kills what the client has said
	// nothing about for too long.
	silenced     = "macshell: heard nothing from your computer"
	statusKilled = 130
	// How many of watch's intervals it waits after a failure.
	retryAfter = 5
	// How often watch tries a change that may not have reached the Mac.
	deliveries = 3
	treeRef    = "refs/worktree/macshell/tree"
)

var (
	heartbeat    = 5 * time.Second
	silenceLimit = 30 * time.Second
	watchEvery   = time.Second
)

type client struct {
	// noStart fails rather than starts a session.
	noStart bool
	// arch is the architecture asked for, or empty for either.
	arch           string
	stdin          io.Reader
	stdout, stderr io.Writer
}

// request is the first line of supervise's stdin, followed by BundleSize bytes
// of a git bundle, then a line every heartbeat.
type request struct {
	Tree       string        `json:"tree"`
	Args       []string      `json:"args"`
	BundleSize int64         `json:"bundleSize"`
	Silence    time.Duration `json:"silence"`
}

// worktree is the local code that is copied to the Mac.
type worktree struct {
	root string
	// name is the directory it has on the Mac.
	name string
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func currentWorktree(ctx context.Context) (worktree, error) {
	root, err := git(ctx, "", nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return worktree{}, err
	}

	hostname, err := os.Hostname()
	if err != nil {
		return worktree{}, err
	}

	sum := sha256.Sum256([]byte(hostname + "\x00" + root))

	base := strings.TrimLeft(unsafeName.ReplaceAllString(filepath.Base(root), "_"), ".")

	return worktree{root: root, name: fmt.Sprintf("%s-%x", base, sum[:4])}, nil
}

// snapshot writes a tree of the working tree as it is, without what git
// ignores, leaving the index as it was.
func (w worktree) snapshot(ctx context.Context) (string, error) {
	index, err := git(ctx, w.root, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}

	dir, err := os.MkdirTemp("", "macshell-index-")
	if err != nil {
		return "", err
	}
	defer removeAll(dir)

	copied := filepath.Join(dir, "index")
	if err := copyIndex(index, copied); err != nil {
		return "", err
	}

	env := []string{"GIT_INDEX_FILE=" + copied}
	if _, err := git(ctx, w.root, env, "add", "--all"); err != nil {
		return "", err
	}

	return git(ctx, w.root, env, "write-tree")
}

// copyIndex copies the index, so that only files that changed are read. The
// copy keeps its time, by which git knows which files may have changed since
// without their size or time showing it.
func copyIndex(index, copied string) error {
	info, err := os.Stat(index)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return err
	}

	data, err := os.ReadFile(index)
	if err != nil {
		return err
	}

	if err := atomicfile.WriteFile(copied, data); err != nil {
		return err
	}

	return os.Chtimes(copied, info.ModTime(), info.ModTime())
}

// lockedBundle is bundle, one at a time for a worktree, as it goes by a ref.
func (w worktree) lockedBundle(ctx context.Context, dir, since string) (commit, file string, err error) {
	state, err := stateDir()
	if err != nil {
		return "", "", err
	}

	unlock, err := lock(ctx, filepath.Join(state, "bundle-"+w.name), nil)
	if err != nil {
		return "", "", err
	}
	defer unlock()

	return w.bundle(ctx, dir, since)
}

// bundle writes a git bundle of the working tree to a file in dir: only what
// changed since the commit since, or all of it when since is empty. It returns
// the commit bundled.
func (w worktree) bundle(ctx context.Context, dir, since string) (commit, file string, err error) {
	tree, err := w.snapshot(ctx)
	if err != nil {
		return "", "", err
	}

	args := []string{"commit-tree", tree, "-m", "macshell"}
	exclude := []string{}

	if since != "" {
		if _, err := git(ctx, w.root, nil, "cat-file", "-e", since+"^{commit}"); err == nil {
			args = append(args, "-p", since)
			exclude = []string{"^" + since}
		}
	}

	env := []string{
		"GIT_AUTHOR_NAME=macshell", "GIT_AUTHOR_EMAIL=macshell@localhost",
		"GIT_COMMITTER_NAME=macshell", "GIT_COMMITTER_EMAIL=macshell@localhost",
	}

	if commit, err = git(ctx, w.root, env, args...); err != nil {
		return "", "", err
	}

	if _, err := git(ctx, w.root, nil, "update-ref", treeRef, commit); err != nil {
		return "", "", err
	}

	// The ref is only there to name the commit in the bundle: kept, it would
	// keep every file ever sent, and push --mirror would publish them.
	defer func() {
		// Also when ctx was cancelled.
		_, deleteErr := git(context.WithoutCancel(ctx), w.root, nil, "update-ref", "-d", treeRef)
		err = errors.Join(err, deleteErr)
	}()

	file = filepath.Join(dir, "bundle")
	if _, err := git(ctx, w.root, nil, append([]string{"bundle", "create", "--quiet", file, treeRef}, exclude...)...); err != nil {
		return "", "", err
	}

	return commit, file, nil
}

// run copies the working tree to the Mac and runs args there.
func (c *client) run(ctx context.Context, args []string) error {
	w, err := currentWorktree(ctx)
	if err != nil {
		return err
	}

	s, err := c.session(ctx)
	if err != nil {
		return err
	}

	return c.send(ctx, w, s, args)
}

// send copies the working tree to the session, builds checkmuxer there, and
// runs args, if any.
func (c *client) send(ctx context.Context, w worktree, s session, args []string) error {
	err := c.sendOnce(ctx, w, s, args)
	if errors.Is(err, errLostCopy) {
		fmt.Fprintln(c.stderr, "macshell: sending everything")

		err = c.sendOnce(ctx, w, s, args)
	}

	if errors.Is(err, errLostCopy) {
		return fmt.Errorf("%w: %w", errLostCopy, exitError(statusLost))
	}

	return err
}

var errLostCopy = errors.New("the Mac can't apply the changes")

func (c *client) sendOnce(ctx context.Context, w worktree, s session, args []string) error {
	dir, err := os.MkdirTemp("", "macshell-bundle-")
	if err != nil {
		return err
	}
	defer removeAll(dir)

	sentFile := filepath.Join(s.dir, "sent-"+w.name)

	since, err := os.ReadFile(sentFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	commit, file, err := w.lockedBundle(ctx, dir, string(since))
	if err != nil {
		return err
	}

	bundle, err := os.ReadFile(file)
	if err != nil {
		return err
	}

	header, err := json.Marshal(request{Tree: w.name, Args: args, BundleSize: int64(len(bundle)), Silence: silenceLimit})
	if err != nil {
		return err
	}

	cmd, err := c.ssh(ctx, s, "-T", remoteCommand+" supervise")
	if err != nil {
		return err
	}

	var said tail

	// For output that something else still holds open once ssh has ended.
	cmd.WaitDelay = time.Second
	cmd.Stdout = c.stdout
	cmd.Stderr = io.MultiWriter(c.stderr, &said)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ssh: %w", err)
	}

	done := make(chan struct{})
	defer close(done)

	go beat(stdin, append(append(header, '\n'), bundle...), done)

	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	status := 0

	if exit := new(exec.ExitError); errors.As(err, &exit) {
		status = exit.ExitCode()
	} else if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Errorf("ssh: %w", err)
	}

	// ssh was killed, by something else.
	if status < 0 {
		status = statusNoSSH
	}

	switch {
	case status == statusKilled && strings.Contains(said.String(), silenced):
		return fmt.Errorf("%w: %w", errSilenced, exitError(status))
	case status == statusNoSSH:
		fmt.Fprintln(c.stderr, "macshell: exit status 255: the command's, or ssh failed, as it says above. If the Mac can't be reached, `task macos:stop` and another try may help")
	// Nothing ran. A commit can be recorded that never got there, by a run
	// that failed early.
	case status == statusLost && strings.Contains(said.String(), lostCopy):
		if err := os.Remove(sentFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}

		return errLostCopy
	default:
		if err := atomicfile.WriteFile(sentFile, []byte(commit)); err != nil {
			return err
		}
	}

	if status != 0 {
		return exitError(status)
	}

	return nil
}

// beat sends first, then a line every heartbeat until done, which tells the
// Mac that the command is still wanted.
func beat(stdin io.WriteCloser, first []byte, done <-chan struct{}) {
	// The command's end ends a failed write too.
	if _, err := stdin.Write(first); err != nil {
		return
	}

	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if _, err := io.WriteString(stdin, "\n"); err != nil {
				return
			}
		}
	}
}

// tail keeps the end of what is written to it.
type tail struct{ bytes.Buffer }

func (t *tail) Write(p []byte) (int, error) {
	n, err := t.Buffer.Write(p)
	if extra := t.Len() - 4096; extra > 0 {
		t.Next(extra)
	}

	return n, err
}

func (c *client) ssh(ctx context.Context, s session, tty, command string) (*exec.Cmd, error) {
	knownHosts := filepath.Join(s.dir, "known_hosts")
	if err := atomicfile.WriteFile(knownHosts, []byte(relayKnownHosts)); err != nil {
		return nil, err
	}

	// A socket's path has to be short, so not in the state directory.
	sockets := fmt.Sprintf("/tmp/macshell-%d", os.Getuid())
	if err := privateDir(sockets); err != nil {
		return nil, err
	}

	return exec.CommandContext(ctx, "ssh",
		"-F", "none",
		"-o", `UserKnownHostsFile="`+knownHosts+`"`,
		"-o", "StrictHostKeyChecking=yes",
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath="+sockets+"/%C",
		"-o", "ControlPersist=60",
		"-o", "ServerAliveInterval=15",
		tty, s.destination, command), nil
}

// watch runs args now and after every change to the working tree.
func (c *client) watch(ctx context.Context, args []string) error {
	w, err := currentWorktree(ctx)
	if err != nil {
		return err
	}

	var (
		// The tree that was run last, and the one that failed to run.
		last, failed string
		failures     int
		// Whether anything has been sent, or tried to: only before that does an
		// error end watch.
		started bool
		// Whether the session was lost under the run of the failed tree.
		dropped bool
	)

	for {
		pause := watchEvery

		tree, err := w.snapshot(ctx)
		if err == nil && tree != last {
			if tree != failed {
				failed, failures, dropped = "", 0, false
			}

			// Only a change starts a session after one was lost, so that stop
			// isn't undone.
			c.noStart = dropped
			err = c.watchRun(ctx, w, args)

			switch {
			case err == nil:
				last, failed, started = tree, "", true
			case (errors.Is(err, errRunEnded) || errors.Is(err, errGaveUp)) && started:
				fmt.Fprintf(c.stderr, "macshell: %v; waiting for a change\n", err)

				last, failed, err = tree, "", nil
			case errors.Is(err, errUndelivered):
				dropped, started = true, true
				// A command can exit 255 too, so not forever.
				if failures++; failures == deliveries {
					fmt.Fprintf(c.stderr, "macshell: %v; waiting for a change\n", err)

					last, failed, err = tree, "", nil
				}
			}
		}

		// Such as a file that went while git read it, or GitHub not answering.
		if err != nil {
			if !started || ctx.Err() != nil {
				return err
			}

			fmt.Fprintf(c.stderr, "macshell: %v; trying again\n", err)
			// A failed snapshot says nothing about what has been run.
			if tree != "" {
				last, failed = "", tree
			}

			pause = retryAfter * watchEvery
		}

		if err := sleep(ctx, pause); err != nil {
			return err
		}
	}
}

// watchRun is one of watch's runs, whose failing command is no error.
func (c *client) watchRun(ctx context.Context, w worktree, args []string) error {
	s, err := c.session(ctx)
	if err != nil {
		return err
	}

	err = c.send(ctx, w, s, args)

	status, failed := errors.AsType[exitError](err)
	if err != nil && !failed {
		return err
	}

	if status == statusNoSSH || errors.Is(err, errLostCopy) || errors.Is(err, errSilenced) {
		return fmt.Errorf("%w: exit status %d", errUndelivered, int(status))
	}

	fmt.Fprintf(c.stderr, "macshell: exit status %d; waiting for a change\n", int(status))

	return nil
}

var (
	errUndelivered = errors.New("the change may not have been run on the Mac")
	errSilenced    = errors.New("the Mac stopped hearing from this computer")
)

// shell copies the working tree to the Mac and opens a terminal in it.
func (c *client) shell(ctx context.Context) error {
	w, err := currentWorktree(ctx)
	if err != nil {
		return err
	}

	s, err := c.session(ctx)
	if err != nil {
		return err
	}

	if err := c.send(ctx, w, s, nil); err != nil {
		return err
	}

	// The terminal passes Ctrl-C on to the Mac, which mustn't end ssh here.
	ctx, stop := notifyContext(context.WithoutCancel(ctx), syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cmd, err := c.ssh(ctx, s, "-tt", remoteCommand+" terminal "+w.name)
	if err != nil {
		return err
	}

	// So that ssh restores the terminal.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }

	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.stdin, c.stdout, c.stderr

	err = cmd.Run()
	if exit := new(exec.ExitError); errors.As(err, &exit) {
		return exitError(exit.ExitCode())
	}

	return err
}

func git(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}

	return strings.TrimSpace(string(out)), nil
}
