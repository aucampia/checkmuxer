package main

import (
	"bytes"
	"os"
	"slices"
	"strconv"
)

// processes returns the descendants of root, and the processes that have the
// variable assignment in their environment. Only tests run this on Linux.
func processes(root int, assignment string) ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}

	parents := map[int]int{}

	var marked []int

	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}

		// A process can end while it is read.
		stat, err := os.ReadFile("/proc/" + entry.Name() + "/stat")
		if err != nil {
			continue
		}

		// After the command, which can hold anything: state, then parent.
		fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
		if len(fields) < 2 || string(fields[0]) == "Z" {
			continue
		}

		if parents[pid], err = strconv.Atoi(string(fields[1])); err != nil {
			return nil, err
		}

		environ, err := os.ReadFile("/proc/" + entry.Name() + "/environ")
		if err != nil {
			continue
		}

		if slices.Contains(slices.Collect(nulSeparated(environ)), assignment) {
			marked = append(marked, pid)
		}
	}

	found := append(descendants(root, parents), marked...)
	slices.Sort(found)

	return slices.Compact(found), nil
}

// nulSeparated yields the NUL-terminated strings of data.
func nulSeparated(data []byte) func(func(string) bool) {
	return func(yield func(string) bool) {
		for s := range bytes.SplitSeq(data, []byte{0}) {
			if !yield(string(s)) {
				return
			}
		}
	}
}
