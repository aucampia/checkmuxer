package state_test

import (
	"os/exec"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/state"
)

func TestProcessRuns(t *testing.T) {
	t.Parallel()

	running := exec.Command("sleep", "60")
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := running.Process.Kill(); err != nil {
			t.Errorf("kill: %v", err)
		}

		if err := running.Wait(); err == nil {
			t.Error("sleep 60 exited 0, though killed")
		}
	})

	if !state.ProcessRuns(running.Process.Pid) {
		t.Error("a running process doesn't run")
	}
}

// A child that has exited is a zombie until Wait reaps it, as a collector
// is when init doesn't reap orphans.
func TestProcessRunsNotForAZombie(t *testing.T) {
	t.Parallel()

	exited := exec.Command("true")
	if err := exited.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := exited.Wait(); err != nil {
			t.Errorf("wait: %v", err)
		}
	})

	pid := exited.Process.Pid
	deadline := time.Now().Add(10 * time.Second)

	for state.ProcessRuns(pid) {
		if time.Now().After(deadline) {
			t.Fatal("an exited, unreaped process still runs")
		}

		time.Sleep(10 * time.Millisecond)
	}
}
