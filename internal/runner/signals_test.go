package runner_test

import (
	"bytes"
	"errors"
	"io"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/runner"
)

// These send signals to the test process, so they don't run in parallel.
func TestSignalsReachTheCommand(t *testing.T) {
	const traps = `trap 'exit 7' TERM; trap 'exit 8' INT; `

	tests := []struct {
		name, script string
		want         int
	}{
		{"SIGTERM is passed on", traps + `kill -TERM $PPID; while :; do sleep 0.01; done`, 7},
		// The terminal gives the command its own SIGINT, so only the SIGTERM
		// that follows is passed on.
		{"SIGINT in the same group is not", traps + `kill -INT $PPID; kill -TERM $PPID; while :; do sleep 0.01; done`, 7},
		{"SIGINT outside the group is", `exec setsid sh -c "` + traps + `kill -INT \$PPID; while :; do sleep 0.01; done"`, 8},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, _, _ := run(t, nil, "sh", "-c", tt.script)
			if res.ExitCode != tt.want || !res.Interrupted || res.SignalErr != nil {
				t.Errorf("result = %+v, want exit %d, interrupted", res, tt.want)
			}
		})
	}
}

func TestRunFails(t *testing.T) {
	t.Parallel()

	if _, err := runner.Run(t.Context(), nil, runner.Options{}); err == nil {
		t.Error("Run of no command succeeded")
	}

	res, _, _ := run(t, nil, "/no/such/command")
	if res.ExitCode != runner.ExitNotFound || res.StartErr == nil {
		t.Errorf("result = %+v, want not found", res)
	}

	var stderr bytes.Buffer

	_, err := runner.Run(t.Context(), []string{"echo", "x"}, runner.Options{
		Stdin: nil, Stdout: failingWriter{}, Stderr: io.Writer(&stderr),
	})
	if !errors.Is(err, syscall.EPIPE) {
		t.Errorf("err = %v, want EPIPE", err)
	}
}
