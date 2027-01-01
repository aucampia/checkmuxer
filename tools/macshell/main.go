//go:build unix

// Command macshell runs commands on a GitHub macOS runner, with the local code,
// over the SSH session that the macos-shell.yml workflow hosts with upterm. The
// task macos:* tasks run it.
//
// Usage, on your own computer:
//
//	macshell run -- COMMAND [ARGS...]    run a command on the Mac
//	macshell watch -- COMMAND [ARGS...]  run it again on every saved change
//	macshell shell                       open a terminal on the Mac
//	macshell start                       only start a session
//	macshell stop                        end the session
//
// On the runner, which the workflow and the commands above call:
//
//	macshell host          start the session
//	macshell wait          let it end, stopping an idle one
//	macshell supervise     run a command sent on stdin
//	macshell terminal DIR  open a shell in a copy of the code
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const usage = "usage: macshell run|watch -- COMMAND [ARGS...], or macshell shell|start|stop"

// exitError carries the exit status of what ran on the Mac.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	err := dispatch(ctx, args, stdin, stdout, stderr)

	var status exitError

	switch {
	case err == nil:
		return 0
	case errors.As(err, &status):
		return int(status)
	case errors.Is(err, context.Canceled):
		return 130
	default:
		fmt.Fprintf(stderr, "macshell: %v\n", err)

		return 1
	}
}

func dispatch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}

	name, args := args[0], args[1:]

	// These two handle signals themselves.
	switch name {
	case "supervise":
		return supervise(ctx, stdin, stdout, stderr)
	case "terminal":
		if len(args) != 1 {
			return errors.New(usage)
		}

		return terminal(ctx, args[0], stdin, stdout, stderr)
	}

	ctx, stop := notifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if (name == "run" || name == "watch") && len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}

	c := &client{stdin: stdin, stdout: stdout, stderr: stderr}

	switch {
	case name == "run" && len(args) > 0:
		return c.run(ctx, args)
	case name == "watch" && len(args) > 0:
		return c.watch(ctx, args)
	case name == "shell" && len(args) == 0:
		return c.shell(ctx)
	case name == "start" && len(args) == 0:
		_, err := c.session(ctx)

		return err
	case name == "stop" && len(args) == 0:
		return c.stop(ctx)
	case name == "host" && len(args) == 0:
		return host(ctx, stderr)
	case name == "wait" && len(args) == 0:
		return waitIdle(ctx, stderr)
	default:
		return errors.New(usage)
	}
}
