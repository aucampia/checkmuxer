// Package runner runs the wrapped command: its output goes to the job log as
// it comes, its tail is kept for the check run, and signals reach it.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"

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
	// the command ran.
	Interrupted bool
	// StartErr says why the command couldn't start, if it couldn't.
	StartErr error
	// OutputErr says what failed copying the command's output, such as
	// Stdout, when a Tail was given. The tail still gets all of it.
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
	// terminal is handed over as is.
	Tail *Tail
	// StdoutUntailed keeps stdout out of the tail, for a document such as
	// SARIF that is read whole instead.
	StdoutUntailed bool
	// Env is the command's environment; nil is this process's own.
	Env []string
}

// Run runs argv and waits for it. SIGTERM and SIGHUP sent to checkmuxer are
// passed on to the command. SIGINT is passed on only when the command isn't
// in checkmuxer's process group: a terminal's Ctrl-C already reaches the
// whole group, and a second SIGINT makes some tools skip their cleanup. A
// SIGINT or SIGHUP that is ignored stays ignored, by the command too.
func Run(ctx context.Context, argv []string, opts Options) (Result, error) {
	if len(argv) == 0 {
		return Result{}, errors.New("no command given")
	}

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = opts.Stdin
	cmd.Env = opts.Env

	var p *pipes

	if opts.Tail == nil {
		cmd.Stdout = opts.Stdout
		cmd.Stderr = opts.Stderr
	} else {
		var err error

		p, err = pipeThroughTail(cmd, opts)
		if err != nil {
			return Result{}, err
		}
	}

	sigs := make(chan os.Signal, 4)
	signals.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	defer signal.Stop(sigs)

	if err := cmd.Start(); err != nil {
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

	var (
		interrupted bool
		signalErr   error
	)

	var forwarded sync.WaitGroup

	forwarded.Go(func() {
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				interrupted = true

				if sig == syscall.SIGINT && sameProcessGroup(cmd.Process.Pid) {
					continue
				}

				// The command may have exited since; that leaves nothing to signal.
				if err := cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
					signalErr = errors.Join(signalErr, fmt.Errorf("passing on %v: %w", sig, err))
				}
			}
		}
	})

	waitErr := cmd.Wait()

	close(done)
	forwarded.Wait()
	copied.Wait()

	res := Result{Interrupted: interrupted, SignalErr: signalErr}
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

	for i, s := range []struct {
		dst    io.Writer
		into   *io.Writer
		tailed bool
	}{{opts.Stdout, &cmd.Stdout, !opts.StdoutUntailed}, {opts.Stderr, &cmd.Stderr, true}} {
		pr, pw, err := os.Pipe()
		if err != nil {
			return nil, errors.Join(err, p.closeAll())
		}

		p.readers = append(p.readers, pr)
		p.writers = append(p.writers, pw)
		*s.into = pw
		dst := &keepGoing{w: s.dst}
		out := io.Writer(dst)
		if s.tailed {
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
