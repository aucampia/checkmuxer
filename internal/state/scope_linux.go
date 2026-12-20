package state

import (
	"bytes"
	"errors"
	"fmt"
	"os"
)

// processStart is field 22 of /proc/PID/stat, the start time in clock ticks
// since boot.
func processStart(pid int) (string, error) {
	fields, err := procStat(pid)
	if err != nil {
		return "", err
	}

	// fields[0] is field 3, so field 22 is fields[19].
	return string(fields[19]), nil
}

// zombie says pid has exited but isn't reaped yet: field 3 of
// /proc/PID/stat, its state, is Z.
func zombie(pid int) bool {
	fields, err := procStat(pid)

	return err == nil && string(fields[0]) == "Z"
}

// procStat is /proc/PID/stat's fields from field 3 on, at least 20 of them.
func procStat(pid int) ([][]byte, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil, err
	}

	// The command name, field 2, is in parentheses and can hold spaces.
	_, after, ok := bytes.CutLast(data, []byte{')'})
	if !ok {
		return nil, errors.New("unexpected /proc stat format")
	}

	fields := bytes.Fields(after)
	if len(fields) < 20 {
		return nil, errors.New("unexpected /proc stat format")
	}

	return fields, nil
}
