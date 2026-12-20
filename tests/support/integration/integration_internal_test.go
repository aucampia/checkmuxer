package integration

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestKillGroupOnCancelKillsTheChildrenToo(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	// A child that outlives its parent's kill, holding stdout open, as gh
	// does under ghpace.
	cmd := exec.CommandContext(ctx, "sh", "-c", "sleep 60 & echo $!; wait")

	var stdout bytes.Buffer

	cmd.Stdout = &stdout
	killGroupOnCancel(cmd)

	start := time.Now()

	// Its context ends it, so it fails; what counts is how long it took.
	if err := cmd.Run(); err == nil {
		t.Error("the run ended without its context ending it")
	}

	if took := time.Since(start); took > outputWait+5*time.Second {
		t.Errorf("the run took %s after its context ended", took)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
	if err != nil {
		t.Fatalf("the child's pid: %v", err)
	}

	// Killed, it is gone, or a zombie until init reaps it; either way
	// signal 0 says so within a moment.
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		// ps fails once the pid is gone, which the loop then sees.
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			return
		}

		time.Sleep(50 * time.Millisecond)
	}

	if syscall.Kill(pid, 0) == nil {
		t.Errorf("the child %d still runs", pid)

		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Error(err)
		}
	}
}

func TestNothingThere(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		stderr string
		want   bool
	}{
		{"failed to delete secret CMX_NONE: HTTP 404 (https://api.github.com/repos/o/r/actions/secrets/CMX_NONE)", true},
		{"gh: Not Found (HTTP 404)", true},
		{"ghpace: a call hit GitHub's rate limit earlier, so no more is made", false},
		{"gh: API rate limit exceeded for user ID 1. (HTTP 403)", false},
	} {
		err := fmt.Errorf("gh secret delete: exit status 1: %s", tt.stderr)
		if got := nothingThere(err); got != tt.want {
			t.Errorf("nothingThere(%q) = %t, want %t", tt.stderr, got, tt.want)
		}
	}
}
