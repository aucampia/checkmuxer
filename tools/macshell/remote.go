//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/signals"
)

// marker is set in the environment of what supervise runs, which finds the
// processes that left the command's process tree.
const marker = "MACSHELL_RUN"

// remoteDirs are the directories in $HOME/macshell on the Mac.
type remoteDirs struct{ base, tree, bin, active string }

func newRemoteDirs(tree string) (remoteDirs, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return remoteDirs{}, err
	}

	if tree == "" || tree != filepath.Base(tree) || strings.HasPrefix(tree, ".") {
		return remoteDirs{}, fmt.Errorf("invalid tree name %q", tree)
	}

	base := filepath.Join(home, "macshell")

	return remoteDirs{
		base:   base,
		tree:   filepath.Join(base, "trees", tree),
		bin:    filepath.Join(base, "trees-bin", tree),
		active: filepath.Join(base, "active"),
	}, nil
}

// register marks this process as using the session until the function returned
// is called, which waitIdle goes by.
func (d remoteDirs) register() (func(), error) {
	if err := os.MkdirAll(d.active, 0o700); err != nil {
		return nil, err
	}

	file := filepath.Join(d.active, strconv.Itoa(os.Getpid()))

	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}

	if err := f.Close(); err != nil {
		return nil, err
	}

	return func() {
		_ = os.Remove(file) //nolint:errcheck // waitIdle ignores one whose process is gone.
	}, nil
}

// environ is the environment of what runs in the tree: the step's that hosts
// the session, as the macos job's steps have it.
func (d remoteDirs) environ() ([]string, error) {
	// exec looks commands up in this process's PATH.
	if err := os.Setenv("PATH", d.bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return nil, err
	}

	return append(os.Environ(),
		"GITHUB_WORKSPACE="+d.tree,
		"MISE_TRUSTED_CONFIG_PATHS="+d.base,
	), nil
}

// supervise reads a request from stdin, updates the tree it names, and runs its
// command, killing every process the command started when stdin ends or goes
// quiet, on a signal, and when the command ends.
func supervise(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	ctx, cancel := notifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()

	// A command without a terminal starts with these ignored, unlike in a
	// workflow's step. Catching them resets them in what runs.
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, syscall.SIGTTIN, syscall.SIGTTOU)
	defer signal.Stop(caught)

	var silent atomic.Bool

	quiet := time.AfterFunc(silenceLimit, func() {
		silent.Store(true)
		cancel()
	})
	defer quiet.Stop()

	// So that the client doesn't take it for the command's own end.
	defer func() {
		if silent.Load() {
			fmt.Fprintln(stderr, silenced)

			err = exitError(statusKilled)
		}
	}()

	heard := &heardReader{Reader: stdin, quiet: quiet, silence: silenceLimit}
	in := bufio.NewReader(heard)

	temp, err := os.MkdirTemp("", "macshell-")
	if err != nil {
		return err
	}
	defer removeAll(temp)

	bundle := filepath.Join(temp, "bundle")

	// Before the code arrives, so that the session isn't idle meanwhile.
	session, err := newRemoteDirs("none")
	if err != nil {
		return err
	}

	unregister, err := session.register()
	if err != nil {
		return err
	}
	defer unregister()

	var (
		dirs remoteDirs
		req  request
	)

	// Apart, as a read can't be cancelled.
	received := make(chan error, 1)

	go func() {
		received <- func() error {
			line, err := in.ReadBytes('\n')
			if err != nil {
				return fmt.Errorf("read the request: %w", err)
			}

			if err := json.Unmarshal(line, &req); err != nil {
				return fmt.Errorf("read the request: %w", err)
			}

			if dirs, err = newRemoteDirs(req.Tree); err != nil {
				return err
			}

			heard.silence = req.Silence
			quiet.Reset(req.Silence)

			return receive(bundle, in, req.BundleSize)
		}()
	}()

	select {
	case err := <-received:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}

	go func() {
		// Until the client closes stdin, or the connection goes.
		_, _ = io.Copy(io.Discard, in) //nolint:errcheck // Either way, it is gone.

		cancel()
	}()

	// One command at a time, as load disturbs the signal and timing tests.
	unlock, err := lock(ctx, filepath.Join(dirs.base, "lock"), func() {
		fmt.Fprintln(stderr, "macshell: waiting for another command to end")
	})
	if err != nil {
		return err
	}
	defer unlock()

	if err := dirs.update(ctx, bundle); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// The marker is last, as only the end of the output is kept.
		fmt.Fprintf(stderr, "%v\n%s\n", err, lostCopy)

		// So that the next send, of everything, starts over.
		if err := dirs.remove(ctx); err != nil {
			return err
		}

		return exitError(statusLost)
	}

	env, err := dirs.environ()
	if err != nil {
		return err
	}

	// An earlier build mustn't stand in for one that fails.
	if err := os.Remove(filepath.Join(dirs.bin, "checkmuxer")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// As the macos job does, so that tasks can run checkmuxer.
	build := []string{"mise", "exec", "--", "go", "build", "-buildvcs=false", "-o", filepath.Join(dirs.bin, "checkmuxer"), "."}
	err = supervised(ctx, dirs.tree, env, build, stdout, stderr)
	// With no command it is a terminal's, which a failed build is a reason to
	// want.
	if len(req.Args) == 0 {
		if _, failed := errors.AsType[exitError](err); failed {
			fmt.Fprintln(stderr, "macshell: checkmuxer doesn't build")

			return nil
		}

		return err
	}

	if err != nil {
		return err
	}

	return supervised(ctx, dirs.tree, env, req.Args, stdout, stderr)
}

func receive(file string, in io.Reader, size int64) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	if _, err := io.CopyN(f, in, size); err != nil {
		return errors.Join(fmt.Errorf("receive the code: %w", err), f.Close())
	}

	return f.Close()
}

// heardReader puts off quiet for as long as something is read.
type heardReader struct {
	io.Reader

	quiet   *time.Timer
	silence time.Duration
}

func (r *heardReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n > 0 {
		r.quiet.Reset(r.silence)
	}

	return n, err
}

// remove removes the tree, with what a command run with sudo left in it.
func (d remoteDirs) remove(ctx context.Context) error {
	if os.RemoveAll(d.tree) == nil {
		return nil
	}

	output, err := exec.CommandContext(ctx, "sudo", "-n", "rm", "-rf", "--", d.tree).CombinedOutput()
	if err != nil {
		return fmt.Errorf("can't remove %s: %w: %s", d.tree, err, output)
	}

	return nil
}

// update makes the tree what the bundle holds, keeping what git ignores.
func (d remoteDirs) update(ctx context.Context, bundle string) error {
	if err := os.MkdirAll(d.tree, 0o700); err != nil {
		return err
	}

	for _, args := range [][]string{
		{"init", "--quiet"},
		// Maintenance in the background would outlast the command it came with.
		{"config", "maintenance.auto", "false"},
		{"fetch", "--quiet", bundle, treeRef},
		{"reset", "--quiet", "--hard", "FETCH_HEAD"},
		{"clean", "--quiet", "--force", "-d"},
	} {
		if _, err := git(ctx, d.tree, nil, args...); err != nil {
			return err
		}
	}

	return nil
}

// supervised runs args in a process group of its own, and leaves none of the
// processes it started running.
func supervised(ctx context.Context, dir string, env, args []string, stdout, stderr io.Writer) error {
	id := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	// Not cancelled with ctx, which would kill only the command itself.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = slices.Concat(env, []string{marker + "=" + id})
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Output still held open by a process that escaped mustn't block.
	cmd.WaitDelay = time.Second

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "macshell: %v\n", err)

		return exitError(127)
	}

	var err error

	done := make(chan struct{})

	go func() {
		err = cmd.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}

	if killErr := killAll(ctx, id, cmd.Process.Pid); killErr != nil {
		return killErr
	}

	<-done

	if ctx.Err() != nil {
		return ctx.Err()
	}

	return status(err)
}

// status turns how a command ended into its exit status, as a shell gives it.
func status(err error) error {
	exit := new(exec.ExitError)
	if !errors.As(err, &exit) {
		if errors.Is(err, exec.ErrWaitDelay) {
			return nil
		}

		return err
	}

	if wait, ok := exit.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
		return exitError(128 + int(wait.Signal()))
	}

	return exitError(exit.ExitCode())
}

// killAll kills every descendant of this process, every process that has the
// marker with id, whichever process group each is in, and the process group
// group, if not 0, whose processes may have neither.
func killAll(ctx context.Context, id string, group int) error {
	if group != 0 {
		if err := syscall.Kill(-group, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) && !errors.Is(err, syscall.EPERM) {
			return fmt.Errorf("kill group %d: %w", group, err)
		}
	}

	for range 100 {
		pids, err := processes(os.Getpid(), marker+"="+id)
		if err != nil {
			return err
		}

		if len(pids) == 0 {
			return nil
		}

		for _, pid := range pids {
			if err := kill(ctx, pid); err != nil {
				return err
			}
		}

		<-time.After(20 * time.Millisecond)
	}

	return errors.New("processes are still running after being killed")
}

// kill kills pid, with sudo, which the runner allows, for one of root's.
func kill(ctx context.Context, pid int) error {
	err := syscall.Kill(pid, syscall.SIGKILL)
	if errors.Is(err, syscall.EPERM) {
		// Still running, and so reported, if this fails.
		//nolint:errcheck // See above.
		_ = exec.CommandContext(context.WithoutCancel(ctx), "sudo", "-n", "kill", "-KILL", strconv.Itoa(pid)).Run()

		return nil
	}

	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("kill %d: %w", pid, err)
	}

	return nil
}

// descendants returns the descendants of root in a table of each process's
// parent.
func descendants(root int, parents map[int]int) []int {
	found := []int{root}

	for i := 0; i < len(found); i++ {
		for pid, parent := range parents {
			if parent == found[i] {
				found = append(found, pid)
			}
		}
	}

	return found[1:]
}

// terminal runs an interactive shell in a tree.
func terminal(ctx context.Context, tree string, stdin io.Reader, stdout, stderr io.Writer) error {
	dirs, err := newRemoteDirs(tree)
	if err != nil {
		return err
	}

	// The shell handles the terminal's signals; this process waits for it.
	caught := make(chan os.Signal, 1)
	signals.Notify(caught, os.Interrupt, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(caught)

	// A connection that goes ends the shell and what it started, even what
	// ignores the hangup.
	ctx, cancel := notifyContext(ctx, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()

	unregister, err := dirs.register()
	if err != nil {
		return err
	}
	defer unregister()

	env, err := dirs.environ()
	if err != nil {
		return err
	}

	id := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	cmd := exec.CommandContext(ctx, "bash", "-i")
	cmd.Dir = dirs.tree
	cmd.Env = slices.Concat(env, []string{marker + "=" + id})
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr

	err = cmd.Run()
	if killErr := killAll(context.WithoutCancel(ctx), id, 0); killErr != nil {
		return killErr
	}

	return status(err)
}
