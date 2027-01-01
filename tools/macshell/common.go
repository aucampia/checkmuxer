//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aucampia/checkmuxer/internal/signals"
)

// stateDir is where the session's connection and what was sent to it are kept,
// shared by every worktree.
func stateDir() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}

	dir := filepath.Join(cache, "checkmuxer-macshell")

	return dir, privateDir(dir)
}

// privateDir makes dir, refusing one that others can write to or that isn't
// this user's.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}

	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != os.Getuid() || info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s isn't a directory that only you can write to", dir)
	}

	return nil
}

// lock takes an exclusive lock on the file path, calling waiting once if
// another process holds it.
func lock(ctx context.Context, path string, waiting func()) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}

	unlock := func() {
		_ = f.Close() //nolint:errcheck // Closing releases the lock, and there is nothing to lose.
	}

	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return unlock, nil
		}

		if !errors.Is(err, syscall.EWOULDBLOCK) {
			unlock()

			return nil, fmt.Errorf("lock %s: %w", path, err)
		}

		if waiting != nil {
			waiting()
			waiting = nil
		}

		if err := sleep(ctx, 200*time.Millisecond); err != nil {
			unlock()

			return nil, err
		}
	}
}

// notifyContext is ctx, cancelled on the first of sigs that isn't ignored.
func notifyContext(ctx context.Context, sigs ...os.Signal) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	caught := make(chan os.Signal, 1)
	signals.Notify(caught, sigs...)

	go func() {
		select {
		case <-caught:
			cancel()
		case <-ctx.Done():
		}
	}()

	return ctx, func() {
		signal.Stop(caught)
		cancel()
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// removeAll removes a temporary directory, which is only litter if it stays.
func removeAll(dir string) {
	_ = os.RemoveAll(dir) //nolint:errcheck // Litter in the temporary directory.
}
