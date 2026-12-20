package spec_test

import (
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// reportingJobs are the jobs the reporting commands' fault sweep runs,
// one for each way a job reports a check.
func reportingJobs() []spec.ReportingCase {
	return []spec.ReportingCase{
		{
			Name: "run, passing",
			Steps: []spec.ReportingStep{
				{Script: `checkmuxer run --name lint -- sh -c 'echo lint-out; echo lint-err >&2'`},
			},
			Output:      []string{"lint-out", "lint-err"},
			Conclusions: map[string]string{"lint": "success"},
		},
		{
			Name: "run, failing",
			Steps: []spec.ReportingStep{
				{Script: `checkmuxer run --name test -- sh -c 'echo test-out; exit 3'`, Exit: 3},
			},
			Output:      []string{"test-out"},
			Conclusions: map[string]string{"test": "failure"},
		},
		{
			Name: "begin, tee and end",
			Steps: []spec.ReportingStep{
				{Script: `checkmuxer begin docs`},
				{Script: `echo tee-out | checkmuxer tee docs`},
				{Script: `checkmuxer end docs 1`},
			},
			Output:      []string{"tee-out"},
			Conclusions: map[string]string{"docs": "failure"},
		},
		{
			Name:        "begin --fifo live, fifo and end",
			Steps:       fifoSteps("live"),
			Output:      []string{"fifo-out", "fifo-err"},
			Conclusions: map[string]string{"build": "success"},
		},
		{
			Name:        "begin --fifo at-end, fifo and end",
			Steps:       fifoSteps("at-end"),
			Output:      []string{"fifo-out", "fifo-err"},
			Conclusions: map[string]string{"build": "success"},
		},
		{
			Name: "begin --fifo --eval",
			Steps: []spec.ReportingStep{
				{Script: `( eval "$(checkmuxer begin --fifo --eval --job-log live gen)"; echo eval-out; echo eval-err >&2 )`},
			},
			Output:      []string{"eval-out", "eval-err"},
			Conclusions: map[string]string{"gen": "success"},
		},
		{
			Name: "begin --fifo with no end, left to finalize",
			Steps: []spec.ReportingStep{
				{Script: `checkmuxer begin --fifo --job-log live left`},
				{Script: `out=$(checkmuxer fifo left stdout)`},
				{Script: `echo left-out >"$out"`},
			},
			Output:      []string{"left-out"},
			Conclusions: map[string]string{"left": "cancelled"},
		},
	}
}

// fifoSteps begin a check with --fifo and jobLog, write to its FIFOs, and
// end it.
func fifoSteps(jobLog string) []spec.ReportingStep {
	return []spec.ReportingStep{
		{Script: `checkmuxer begin --fifo --job-log ` + jobLog + ` build`},
		{Script: `out=$(checkmuxer fifo build stdout)`},
		{Script: `err=$(checkmuxer fifo build stderr)`},
		{Script: `{ echo fifo-out; echo fifo-err >&2; } >"$out" 2>"$err"`},
		{Script: `checkmuxer end build 0`},
	}
}

// knownReportingFailures are the reporting sweep's runs that break a
// rule, each by name and rule, with the bug, for the PRs that fix them;
// a fix takes its runs off.
var knownReportingFailures = knownFailures(
	knownFailure{
		bug: "finalize: when it can't take the lock, it neither cancels the check runs left open nor writes the step summary",
		runs: []string{
			"begin --fifo --eval | read-only state during step 2, checkmuxer finalize | B16 state",
			"begin --fifo at-end, fifo and end | read-only state during step 6, checkmuxer finalize | B16 state",
			"begin --fifo live, fifo and end | read-only state during step 6, checkmuxer finalize | B16 state",
			"begin --fifo with no end, left to finalize | read-only state during step 4, checkmuxer finalize | B16 state",
			"begin, tee and end | read-only state during step 4, checkmuxer finalize | B16 state",
			"run, failing | read-only state during step 2, checkmuxer finalize | B16 state",
			"run, passing | read-only state during step 2, checkmuxer finalize | B16 state",
		},
	},
	knownFailure{
		bug: "run: when it can't write the journal, it still reports the check run, which finalize's step summary then leaves out",
		runs: []string{
			"run, failing | read-only state during step 1, checkmuxer run --name test -- sh -c 'echo test-out; exit 3' | B16 state",
			"run, passing | read-only state during step 1, checkmuxer run --name lint -- sh -c 'echo lint-out; echo lint-err >&2' | B16 state",
		},
	},
	knownFailure{
		bug: "end: with --job-log at-end, when it can't take the lock, it doesn't print the output, and nothing later does",
		runs: []string{
			"begin --fifo at-end, fifo and end | read-only state during step 5, checkmuxer end build 0 | B16 output",
		},
	},
)

// B16: each request to GitHub and each step's writes to the state
// directory fail in turn, and the job neither fails nor loses its output,
// and what is left is what docs/state.md's Cases say.
func TestReportingFaultSweep(t *testing.T) {
	t.Parallel()

	spec.ReportingSweep(t, reportingJobs(), knownReportingFailures)
}
