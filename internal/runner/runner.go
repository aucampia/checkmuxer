// Package runner runs the wrapped command: its output goes to the job log as
// it comes, its tail is kept for the check run, and signals reach it.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/signals"
)

// Exit codes a shell uses when it can't run a command.
const (
	ExitCannotExecute = 126
	ExitNotFound      = 127
	exitSignalBase    = 128
)

// Result is how the command ended.
type Result struct {
	ExitCode int
	// Signal is the signal that killed the command, or 0.
	Signal syscall.Signal
	// Interrupted says checkmuxer itself got SIGINT, SIGTERM or SIGHUP while
	// the command ran, or as it ended.
	Interrupted bool
	// Release gives the signals Run catches their defaults back, and returns
	// the first SIGHUP, SIGINT or SIGTERM that arrived after the command ended
	// and isn't counted in Interrupted,
	// or nil. Until it is called, one doesn't end checkmuxer, so that it can
	// report the command, but a SIGINT after it does. It is nil when the
	// command didn't run.
	Release func() os.Signal
	// StartErr says why the command couldn't start, if it couldn't.
	StartErr error
	// OutputErr says what failed copying the command's output, such as
	// Stdout, when it went through a pipe. A tail still gets all of it.
	OutputErr error
	// SignalErr says why a signal couldn't be passed on to the command.
	SignalErr error
}

// Options configure Run.
type Options struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Tail, when set, gets a copy of stdout and stderr. Without it, the
	// command writes to Stdout and Stderr itself, so an *os.File such as a
	// terminal is handed over as is, but for stdout with StdoutUntailed.
	Tail *Tail
	// StdoutUntailed keeps stdout out of the tail, for a document such as
	// SARIF that is read whole instead.
	StdoutUntailed bool
	// Env is the command's environment; nil is this process's own.
	Env []string
}

// passedOn are the signals meant for the command that checkmuxer can catch.
var passedOn = []os.Signal{
	syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM,
	syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGALRM, syscall.SIGWINCH,
}

// Run runs argv and waits for it, passing on the signals checkmuxer gets. A
// SIGINT or SIGHUP that is ignored stays ignored, by the command too.
func Run(ctx context.Context, argv []string, opts Options) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("no command given")
	}

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = opts.Stdin
	cmd.Env = opts.Env

	var p *pipes

	// StdoutUntailed has a pipe too, so that Wait returns when the command ends
	// rather than when whatever holds its stdout does.
	if opts.Tail == nil && !opts.StdoutUntailed {
		cmd.Stdout = opts.Stdout
		cmd.Stderr = opts.Stderr
	} else {
		var err error

		p, err = pipeThroughTail(cmd, opts)
		if err != nil {
			return Result{}, err
		}
	}

	sigs := make(chan os.Signal, 16)
	signals.Notify(sigs, passedOn...)

	cmd, err := start(ctx, cmd)
	if err != nil {
		signal.Stop(sigs)
		return startFailure(errors.Join(err, p.closeAll())), nil
	}

	var copied sync.WaitGroup

	var closeErr error

	if p != nil {
		closeErr = p.closeWriters()

		for _, c := range p.copies {
			copied.Go(c)
		}
	}

	done := make(chan struct{})
	f := forwarder{process: cmd.Process, seen: map[os.Signal]bool{}}

	var forwarded sync.WaitGroup

	forwarded.Go(func() {
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				f.pass(sig)
			}
		}
	})

	waitErr := cmd.Wait()

	close(done)
	forwarded.Wait()

	// macOS signals the processes of a group one after another, so the command
	// can have ended before a signal sent to both reaches checkmuxer.
	if runtime.GOOS == "darwin" {
		f.noteFor(ctx, sigs, inFlight)
	}

	// Once the command has ended, only the signals that stop stay caught. They
	// are caught anew before the others are let go, so that none goes
	// uncaught, and signal.Stop returns once those on their way have arrived.
	// So what is in either channel by then, such as one sent to the group that
	// the command handled, is taken to have come while it ran, though one that
	// landed just after can't be told apart.
	//
	// Such a one marks the run interrupted, and leaves its exit code as the
	// command's.
	late := make(chan os.Signal, cap(sigs))
	signals.Notify(late, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	signal.Stop(sigs)

	for _, c := range []chan os.Signal{sigs, late} {
		for len(c) > 0 {
			f.note(<-c)
		}
	}

	// A process the command left behind can keep its output open, so the
	// signals are read while that is copied too.
	res := Result{Interrupted: f.interrupted, SignalErr: f.err, Release: hold(late)}

	copied.Wait()

	if p != nil {
		res.OutputErr = errors.Join(append(p.errs, closeErr)...)
	}

	var exitErr *exec.ExitError
	switch {
	case waitErr == nil:
	case errors.As(waitErr, &exitErr):
		res.ExitCode = exitErr.ExitCode()

		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			res.Signal = ws.Signal()
			res.ExitCode = exitSignalBase + int(ws.Signal())
		}
	default:
		return res, waitErr
	}

	return res, nil
}

// Exec replaces this process with argv, through replace, which is
// syscall.Exec outside tests, and environ as the command's environment. So the
// command has this process's signals, terminal and file descriptors. It
// returns only when the command couldn't start.
func Exec(ctx context.Context, argv, environ []string, replace func(path string, argv, environ []string) error) Result {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = environ

	if cmd.Err != nil {
		return startFailure(cmd.Err)
	}

	path, args := cmd.Path, cmd.Args

	// As cmd.Start would have it, with each variable once.
	env := cmd.Environ()

	err := replace(path, args, env)
	if errors.Is(err, syscall.ENOEXEC) && isText(path) {
		path, args = shell, shellArgs(path, args)
		err = replace(path, args, env)
	}

	if err == nil {
		return Result{}
	}

	return startFailure(&os.PathError{Op: "exec", Path: path, Err: err})
}

const shell = "/bin/sh"

// shellArgs is how /bin/sh is given the script at path, run as args.
func shellArgs(path string, args []string) []string {
	return append([]string{shell, "--", path}, args[1:]...)
}

// inFlight is how long after the command ends a signal sent to its group is
// waited for on macOS.
const inFlight = 50 * time.Millisecond

// hold keeps reading sigs once the command has ended, for Result.Release.
func hold(sigs chan os.Signal) func() os.Signal {
	var (
		first   os.Signal
		reading sync.WaitGroup
	)

	done := make(chan struct{})
	note := func(sig os.Signal) {
		if first == nil {
			first = sig
			return
		}

		// A runner can send SIGTERM again and again, as mise does each time
		// another task fails, and a terminal that closes several SIGHUPs, so
		// only a SIGINT ends the reporting.
		if sig != syscall.SIGINT {
			return
		}

		// With the default back, the signal sent again ends checkmuxer.
		signal.Stop(sigs)

		if s, ok := sig.(syscall.Signal); ok && syscall.Kill(os.Getpid(), s) != nil {
			return
		}
	}

	reading.Go(func() {
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				note(sig)
			}
		}
	})

	return sync.OnceValue(func() os.Signal {
		signal.Stop(sigs)
		close(done)
		reading.Wait()

		for len(sigs) > 0 {
			note(<-sigs)
		}

		return first
	})
}

// stops says whether sig asks checkmuxer to stop.
func stops(sig os.Signal) bool {
	return sig == syscall.SIGHUP || sig == syscall.SIGINT || sig == syscall.SIGTERM
}

// start starts cmd and returns it, or, for a script without a #! line, the
// command that hands it to /bin/sh, as a shell does.
func start(ctx context.Context, cmd *exec.Cmd) (*exec.Cmd, error) {
	err := cmd.Start()
	if !errors.Is(err, syscall.ENOEXEC) || !isText(cmd.Path) {
		return cmd, err
	}

	sh := exec.CommandContext(ctx, shell, shellArgs(cmd.Path, cmd.Args)[1:]...)
	sh.Stdin, sh.Stdout, sh.Stderr, sh.Env = cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env

	return sh, sh.Start()
}

// isText says whether the file at path can be a script: one with a NUL byte
// in its first line is a binary that this system can't run.
func isText(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}

	head := make([]byte, 128)
	n, err := file.Read(head)
	if closeErr := file.Close(); closeErr != nil || err != nil && !errors.Is(err, io.EOF) {
		return false
	}

	line, _, _ := bytes.Cut(head[:n], []byte("\n"))

	return !bytes.ContainsRune(line, 0)
}

// forwarder passes the signals checkmuxer gets on to the command.
type forwarder struct {
	process     *os.Process
	seen        map[os.Signal]bool
	interrupted bool
	err         error
}

// noteFor notes what arrives on sigs for d.
func (f *forwarder) noteFor(ctx context.Context, sigs <-chan os.Signal, d time.Duration) {
	over := time.After(d)

	for {
		select {
		case sig := <-sigs:
			f.note(sig)
		case <-over:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (f *forwarder) note(sig os.Signal) {
	if stops(sig) {
		f.interrupted = true
	}
}

func (f *forwarder) pass(sig os.Signal) {
	f.note(sig)

	first := !f.seen[sig]
	f.seen[sig] = true

	// A terminal sends these to its whole foreground process group, so the
	// command has them already, and a second SIGINT makes some tools skip
	// their cleanup. One sent again is passed on, so that it gets through.
	fromTerminal := sig == syscall.SIGWINCH || first && (sig == syscall.SIGINT || sig == syscall.SIGQUIT)
	if fromTerminal && sameProcessGroup(f.process.Pid) && inForeground() {
		return
	}

	// The command may have exited since; that leaves nothing to signal.
	if err := f.process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		f.err = errors.Join(f.err, fmt.Errorf("passing on %v: %w", sig, err))
	}
}

// inForeground says whether checkmuxer is in the foreground process group of
// its controlling terminal.
func inForeground() bool {
	terminal, err := os.OpenFile("/dev/tty", os.O_RDONLY|syscall.O_NOCTTY, 0)
	if err != nil {
		return false
	}

	group, err := unix.IoctlGetInt(int(terminal.Fd()), unix.TIOCGPGRP)

	return errors.Join(err, terminal.Close()) == nil && group == syscall.Getpgrp()
}

type pipes struct {
	readers, writers []*os.File
	copies           []func()
	// errs has each copy's first error, set before the copy returns.
	errs []error
}

// pipeThroughTail gives the command a pipe for stdout and one for stderr,
// each copied to its writer and the tail once the command has started. A
// writer that fails, such as a closed stdout, doesn't stop the copy, so the
// tail still gets everything.
func pipeThroughTail(cmd *exec.Cmd, opts Options) (*pipes, error) {
	p := &pipes{errs: make([]error, 2)}
	cmd.Stderr = opts.Stderr

	for i, s := range []struct {
		dst    io.Writer
		into   *io.Writer
		tailed bool
	}{{opts.Stdout, &cmd.Stdout, !opts.StdoutUntailed}, {opts.Stderr, &cmd.Stderr, true}} {
		// Without a tail, stderr stays as it is, such as a terminal.
		if opts.Tail == nil && i == 1 {
			break
		}

		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, errors.Join(err, p.closeAll())
		}

		p.readers = append(p.readers, pr)
		p.writers = append(p.writers, pw)
		*s.into = pw
		dst := &keepGoing{w: s.dst}
		out := io.Writer(dst)
		if s.tailed && opts.Tail != nil {
			out = io.MultiWriter(dst, opts.Tail.Writer())
		}

		p.copies = append(p.copies, func() {
			_, err := io.Copy(out, pr)
			p.errs[i] = errors.Join(dst.err, err, pr.Close())
		})
	}

	return p, nil
}

// closeWriters closes checkmuxer's copies of the write ends once the
// command has its own, so the reads end when the command's do.
func (p *pipes) closeWriters() error {
	var errs []error
	for _, w := range p.writers {
		errs = append(errs, w.Close())
	}

	return errors.Join(errs...)
}

func (p *pipes) closeAll() error {
	if p == nil {
		return nil
	}

	errs := []error{p.closeWriters()}
	for _, r := range p.readers {
		errs = append(errs, r.Close())
	}

	return errors.Join(errs...)
}

func startFailure(err error) Result {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return Result{ExitCode: ExitNotFound, StartErr: err}
	}

	return Result{ExitCode: ExitCannotExecute, StartErr: err}
}

func sameProcessGroup(pid int) bool {
	childGroup, err := syscall.Getpgid(pid)
	return err == nil && childGroup == syscall.Getpgrp()
}

// keepGoing writes to w until it fails, then keeps its first error and
// takes every later write without writing it.
type keepGoing struct {
	w   io.Writer
	err error
}

func (k *keepGoing) Write(p []byte) (int, error) {
	if k.err == nil {
		_, k.err = k.w.Write(p)
	}

	return len(p), nil
}
