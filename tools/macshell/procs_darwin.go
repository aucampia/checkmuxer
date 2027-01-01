package main

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// processes returns the descendants of root, and the processes that have the
// variable assignment in their environment.
func processes(root int, assignment string) ([]int, error) {
	// -E adds each process's environment to its command.
	cmd := exec.CommandContext(context.Background(), "ps", "-axEww", "-o", "pid=,ppid=,command=")

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}

	parents := map[int]int{}

	var marked []int

	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}

		pid, pidErr := strconv.Atoi(fields[0])
		parent, parentErr := strconv.Atoi(fields[1])

		if pidErr != nil || parentErr != nil || pid == cmd.Process.Pid {
			continue
		}

		parents[pid] = parent

		if slices.Contains(fields[2:], assignment) {
			marked = append(marked, pid)
		}
	}

	found := append(descendants(root, parents), marked...)
	slices.Sort(found)

	return slices.Compact(found), nil
}
