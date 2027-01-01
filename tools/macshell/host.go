//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"github.com/aucampia/checkmuxer/internal/atomicfile"
	"github.com/aucampia/checkmuxer/internal/state"
)

const (
	sessionName = "macshell"
	// Only this account's SSH keys can connect.
	maintainer = "aucampia"
)

var (
	idleLimit = time.Hour
	idleCheck = 30 * time.Second
)

// host starts the session in the background, and writes what is needed to
// connect to it to session.json in $RUNNER_TEMP.
func host(ctx context.Context, stderr io.Writer) error {
	temp := os.Getenv("RUNNER_TEMP")
	if temp == "" {
		return errors.New("RUNNER_TEMP isn't set: only the workflow hosts a session")
	}

	knownHosts := filepath.Join(temp, "macshell-known_hosts")
	if err := atomicfile.WriteFile(knownHosts, []byte(relayKnownHosts)); err != nil {
		return err
	}

	// Without --accept and --allow-exec, upterm asks at a terminal, which the
	// runner hasn't got.
	cmd := exec.CommandContext(ctx, "upterm", "host", "--detach", "--accept", "--allow-exec",
		"--name", sessionName, "--output", "json", "--known-hosts", knownHosts,
		"--authorized-user", "github:"+maintainer, "--", "bash")
	cmd.Stderr = stderr

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("upterm host: %w", err)
	}

	return atomicfile.WriteFile(filepath.Join(temp, "session.json"), out)
}

// waitIdle waits for the session to end, ending it once it has been idle for
// idleLimit.
func waitIdle(ctx context.Context, stderr io.Writer) error {
	dirs, err := newRemoteDirs("none")
	if err != nil {
		return err
	}

	// Made now, so its modification time starts the idle time.
	if err := os.MkdirAll(dirs.active, 0o700); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "upterm", "session", "wait", sessionName)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("upterm session wait: %w", err)
	}

	done := make(chan error, 1)

	go func() { done <- cmd.Wait() }()

	ticker := time.NewTicker(idleCheck)
	defer ticker.Stop()

	for {
		select {
		case err := <-done:
			return err
		case <-ticker.C:
			idle, err := idleFor(dirs.active)
			if err != nil {
				return err
			}

			if idle < idleLimit {
				continue
			}

			fmt.Fprintf(stderr, "macshell: idle for %s, ending the session\n", idleLimit)

			stop := exec.CommandContext(ctx, "upterm", "session", "stop", sessionName)
			stop.Stderr = stderr

			if err := stop.Run(); err != nil {
				return fmt.Errorf("upterm session stop: %w", err)
			}

			return <-done
		}
	}
}

// idleFor is how long nothing has used the session: nothing while a process
// that registered in active still runs, and otherwise the time since the last
// one came or went.
func idleFor(active string) (time.Duration, error) {
	entries, err := os.ReadDir(active)
	if err != nil {
		return 0, err
	}

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && state.ProcessRuns(pid) {
			// So that the idle time starts when it ends, even if it is killed
			// before it can remove its file.
			now := time.Now()

			return 0, os.Chtimes(active, now, now)
		}
	}

	info, err := os.Stat(active)
	if err != nil {
		return 0, err
	}

	return time.Since(info.ModTime()), nil
}
