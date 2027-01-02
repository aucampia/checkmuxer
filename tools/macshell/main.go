//go:build unix

// Command macshell runs commands on a GitHub macOS runner, with the local code,
// over the SSH session that the macos-shell.yml workflow hosts with upterm. The
// task macos:* tasks run it.
//
// Usage, on your own computer:
//
//	macshell run [-arch ARCH] -- COMMAND [ARGS...]    run a command on the Mac
//	macshell watch [-arch ARCH] -- COMMAND [ARGS...]  run it again on every saved change
//	macshell shell [-arch ARCH]                       open a terminal on the Mac
//	macshell start [-arch ARCH]                       only start a session
//	macshell stop                                     end the sessions
//
// ARCH is arm64 or x86_64. Without it, a running session of either is used,
// and an x86_64 one, for which a runner comes sooner, is started when none
// runs.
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
	"flag"
	"fmt"
	"io"
	"os"
	"syscall"
)

const usage = "usage: macshell run|watch [-arch ARCH] -- COMMAND [ARGS...], macshell shell|start [-arch ARCH], or macshell stop"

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

// parseArch takes -arch off args, and what ends the flags.
func parseArch(args []string, stderr io.Writer) (arch string, rest []string, err error) {
	flags := flag.NewFlagSet("macshell", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&arch, "arch", "", "the Mac's architecture: arm64 or x86_64")

	if err := flags.Parse(args); err != nil {
		return "", nil, errors.New(usage)
	}

	if arch != "" && arch != archARM && arch != archIntel {
		return "", nil, fmt.Errorf("-arch is %s or %s, not %q", archARM, archIntel, arch)
	}

	return arch, flags.Args(), nil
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

	c := &client{stdin: stdin, stdout: stdout, stderr: stderr}

	if name == "run" || name == "watch" || name == "shell" || name == "start" {
		var err error
		if c.arch, args, err = parseArch(args, stderr); err != nil {
			return err
		}
	}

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
