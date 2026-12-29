package spec_test

import (
	"slices"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

// checkRunNames are the names of the fake's check runs, sorted.
func checkRunNames(fake *githubfake.Server) []string {
	var names []string
	for _, run := range fake.CheckRuns() {
		names = append(names, run.Name)
	}

	slices.Sort(names)

	return names
}

func wantCheckRuns(t *testing.T, fake *githubfake.Server, want ...string) {
	t.Helper()

	slices.Sort(want)

	if got := checkRunNames(fake); !slices.Equal(got, want) {
		t.Errorf("check runs = %q, want %q", got, want)
	}
}
