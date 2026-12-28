package runner_test

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/runner"
)

func TestMain(m *testing.M) {
	// Ignored, as in a script's background job, SIGINT would be left so by
	// Run and by the command it starts.
	if signal.Ignored(syscall.SIGINT) {
		signal.Notify(make(chan os.Signal, 1), syscall.SIGINT)
	}

	os.Exit(m.Run())
}

// These send signals to the test process, so they don't run in parallel.
func TestSignalsReachTheCommand(t *testing.T) {
	const (
		traps = `trap 'exit 7' TERM; trap 'exit 8' INT; `
		// Bounded, so a signal that never arrives fails the test, not hangs it.
		wait = `i=0; while [ $i -lt 3000 ]; do sleep 0.01; i=$((i+1)); done; exit 9`
	)

	outside := `trap "exit 7" TERM; trap "exit 8" INT; kill -INT $PPID; ` + wait

	tests := []struct {
		name, script string
		want         int
	}{
		{"SIGTERM is passed on", traps + `kill -TERM $PPID; ` + wait, 7},
		// The terminal gives the command its own SIGINT, so only the SIGTERM
		// that follows is passed on.
		{"SIGINT in the same group is not", traps + `kill -INT $PPID; kill -TERM $PPID; ` + wait, 7},
		{"SIGINT outside the group is", `exec setsid sh -c '` + outside + `'`, 8},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := exec.LookPath("setsid"); err != nil && strings.Contains(tt.script, "setsid") {
				t.Skip("no setsid, as on macOS")
			}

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
