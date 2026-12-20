package spec

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
)

// ReportingCase is a job the reporting commands' fault sweep runs: steps
// run one after another in one shell, as a job's steps do, then finalize.
type ReportingCase struct {
	// Name names the job.
	Name string
	// Steps are the job's steps, finalize left out.
	Steps []ReportingStep
	// Output are the lines the job's commands print, each of which
	// reaches the job log whatever fails.
	Output []string
	// Conclusions are the check runs the job makes, by name, each with the
	// conclusion it gets without a fault.
	Conclusions map[string]string
}

// ReportingStep is one step of a ReportingCase.
type ReportingStep struct {
	// Script is shell code, whose exit status is the step's.
	Script string
	// Exit is what the step exits with, whatever fails: a wrapped
	// command's code for run, 0 for the other reporting commands.
	Exit int
}

// finalizeStep ends every job, as the action's post step does.
var finalizeStep = ReportingStep{Script: "checkmuxer finalize", Exit: 0}

// ReportingSweep is the fault sweep of the reporting commands. It runs
// each case once, recording its requests to GitHub. Then, each in a fresh
// state directory and fake, it runs the case again failing one thing: each
// request once with a 500 and once as a spent rate limit, and each step's
// writes to the state directory by making it read-only while the step
// runs. After each run it checks "A fault never fails the job" (B16), and
// lists what breaks it.
//
// A run breaking a rule fails the test unless known names the run and
// the rule, as Sweep's known failures do.
func ReportingSweep(t *testing.T, cases []ReportingCase, known map[string]string) {
	t.Helper()

	sweep := newKnownRuns(t, known)

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			reportingCase(t, c, sweep)
		})
	}
}

func reportingCase(t *testing.T, c ReportingCase, sweep *knownRuns) {
	t.Helper()

	fake := Fake(t)
	res := c.run(t, fake, fault{})

	if problems := c.base(res); len(problems) > 0 {
		t.Fatalf("without a fault:\n  %s", strings.Join(problems, "\n  "))
	}

	faults := requestFaults(fake.Requests(), 0, false)

	// A read-only directory fails writes in it, but not for root. A step
	// that runs no checkmuxer writes nothing there.
	if os.Geteuid() != 0 {
		for i, step := range c.steps() {
			if !strings.Contains(step.Script, "checkmuxer ") {
				continue
			}

			faults = append(faults, fault{
				name: fmt.Sprintf("%s state during step %d, %s", faultReadOnly, i+1, firstLine(step.Script)), during: i + 1,
			})
		}
	}

	runs := []string{c.Name + " | base"}
	for _, f := range faults {
		runs = append(runs, c.Name+" | "+f.name)
	}

	sweep.makes(c.Name, runs)
	sweep.judge(t, c.Name+" | base", c.check(res))

	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()

			fake := Fake(t)
			if f.fail != nil {
				fake.Fail(*f.fail)
			}

			sweep.judge(t, c.Name+" | "+f.name, c.check(c.run(t, fake, f)))
		})
	}
}

func (c ReportingCase) steps() []ReportingStep {
	return append(slices.Clone(c.Steps), finalizeStep)
}

// reportingRun is how a job ran: its job log, each step's exit code, and
// what it left behind.
type reportingRun struct {
	Result
	exits     []int
	checkRuns []githubfake.CheckRun
	summary   string
	journal   []state.Record
	errs      []error
}

// run runs the job against fake, with the state directory read-only
// during the step f names, if any.
func (c ReportingCase) run(t *testing.T, fake *githubfake.Server, f fault) reportingRun {
	t.Helper()

	env := ActionsEnv(t, fake)
	exits := t.TempDir()
	summary := filepath.Join(t.TempDir(), "summary.md")
	env["GITHUB_STEP_SUMMARY"] = summary
	env[exitsVar] = exits

	res := Shell(t, Options{Env: env}, jobScript(c.steps(), f.during))

	t.Logf("exit %d\n%s", res.ExitCode, indent(res.Stdout+res.Stderr))

	if res.TimedOut {
		t.Fatalf("the job hung, and was killed; left running:\n%s", indent(res.Left))
	}

	out := reportingRun{Result: res, checkRuns: fake.CheckRuns()}

	for i := range c.steps() {
		data, err := os.ReadFile(filepath.Join(exits, strconv.Itoa(i+1)))
		if err != nil {
			t.Fatalf("step %d didn't finish: %v", i+1, err)
		}

		code, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil {
			t.Fatal(err)
		}

		out.exits = append(out.exits, code)
	}

	if data, err := os.ReadFile(summary); err == nil {
		out.summary = string(data)
	}

	out.journal, out.errs = Journal(t, env)

	return out
}

// jobScript runs steps one after another, writing each one's exit code to
// a file of its own in the directory exitsVar names, with the state
// directory read-only during the step during names, if any.
func jobScript(steps []ReportingStep, during int) string {
	var script strings.Builder

	for i, step := range steps {
		if during == i+1 {
			script.WriteString(collectorsStarted + readOnlyState)
		}

		fmt.Fprintf(&script, "%s\necho \"$?\" >\"$%s/%d\"\n", step.Script, exitsVar, i+1)

		if during == i+1 {
			script.WriteString(`chmod -R u+w "$CHECKMUXER_STATE_DIR"` + "\n")
		}
	}

	return script.String()
}

// exitsVar names the directory each step's exit code is written to, in
// the job's environment, so the script needn't quote its path.
const exitsVar = "SPEC_SWEEP_EXITS"

// collectorsStarted waits, for up to 10 seconds, for each collector an
// earlier step started to have opened its session's log, so a fault fails
// only its own step's writes rather than a collector still starting. The
// collector opens its FIFOs after its log, which readOnlyState leaves
// alone.
const collectorsStarted = `started() {
	n=0
	while [ -p "$1/stdout" ] && [ ! -e "$1/log" ] && [ "$n" -lt 1000 ]; do sleep 0.01; n=$((n + 1)); done
}
for d in "$CHECKMUXER_STATE_DIR"/*/sessions/*; do started "$d"; done
`

// readOnlyState makes the state directory and its files read-only, but for
// the FIFOs: opening one is how a collector and a writer meet, not a write
// to the state directory.
const readOnlyState = `find "$CHECKMUXER_STATE_DIR" ! -type p -exec chmod a-w {} +
`

// base checks the run without a fault made the check runs it should.
func (c ReportingCase) base(r reportingRun) []string {
	var problems []string

	for _, cr := range r.checkRuns {
		if want := c.Conclusions[cr.Name]; cr.Status != "completed" || cr.Conclusion != want {
			problems = append(problems, fmt.Sprintf("check run %s is %s %s, want completed %s", cr.Name, cr.Status, cr.Conclusion, want))
		}
	}

	if len(r.checkRuns) != len(c.Conclusions) {
		problems = append(problems, fmt.Sprintf("%d check runs, want %d", len(r.checkRuns), len(c.Conclusions)))
	}

	return problems
}

// check checks "A fault never fails the job" (B16) for a run: each step
// exits as it would without a fault, the commands' output reaches the job
// log whole, and what is left is what docs/state.md's Cases say.
func (c ReportingCase) check(r reportingRun) []string {
	var problems []string

	for i, step := range c.steps() {
		if r.exits[i] != step.Exit {
			problems = append(problems, fmt.Sprintf("B16 exit: step %d, %s, exits %d, want %d", i+1, firstLine(step.Script), r.exits[i], step.Exit))
		}
	}

	if r.ExitCode != 0 {
		problems = append(problems, fmt.Sprintf("B16 exit: the job's shell exits %d, want 0", r.ExitCode))
	}

	for _, line := range c.Output {
		if n := wholeLines(r.Stdout, line) + wholeLines(r.Stderr, line); n != 1 {
			problems = append(problems, fmt.Sprintf("B16 output: %q reaches the job log %d times, want once", line, n))
		}
	}

	return append(problems, c.left(r)...)
}

// summaryLine is a check run's line in the step summary.
var summaryLine = regexp.MustCompile(`(?m)^- (\S+) \[?([^]:]+)`)

// left checks what the job left: a journal that reads whole, each check
// run completed with the conclusion it gets without a fault or cancelled,
// or shown as one finalize couldn't cancel, each once in the step summary,
// and no collector still running.
func (c ReportingCase) left(r reportingRun) []string {
	var problems []string

	for _, err := range r.errs {
		problems = append(problems, "B16 state: the journal has a line it can't read: "+err.Error())
	}

	listed := map[string][]string{}
	for _, m := range summaryLine.FindAllStringSubmatch(r.summary, -1) {
		listed[m[2]] = append(listed[m[2]], m[1])
	}

	made := map[string]int{}

	for _, cr := range r.checkRuns {
		made[cr.Name]++

		want, ok := c.Conclusions[cr.Name]

		switch {
		case !ok:
			problems = append(problems, "B16 state: made a check run "+cr.Name+", which the job has none of")
		case cr.Status == "completed" && cr.Conclusion != want && cr.Conclusion != "cancelled":
			problems = append(problems, fmt.Sprintf("B16 state: check run %s concludes %s, want %s or cancelled", cr.Name, cr.Conclusion, want))
		case cr.Status != "completed" && !slices.Contains(listed[cr.Name], "⏳"):
			problems = append(problems, fmt.Sprintf("B16 state: check run %s is left %s, and the step summary doesn't show it as one finalize couldn't cancel", cr.Name, cr.Status))
		}
	}

	// The summary lists each check the journal started, with ➖ for one
	// never created.
	started := maps.Clone(made)

	for _, rec := range r.journal {
		if rec.Event == state.EventStart || rec.Event == state.EventOpened {
			started[rec.Name] = made[rec.Name]
		}
	}

	// A check whose creation failed has no check run, but still a line.
	if len(started) > 0 && !strings.HasPrefix(r.summary, "## Checks\n") {
		problems = append(problems, fmt.Sprintf("B16 state: the step summary is %q, want a ## Checks heading", r.summary))
	}

	for _, name := range slices.Sorted(maps.Keys(started)) {
		if made[name] > 1 {
			problems = append(problems, fmt.Sprintf("B16 state: made %d check runs %s, want one", made[name], name))
		}

		if len(listed[name]) != 1 {
			problems = append(problems, fmt.Sprintf("B16 state: the step summary lists check run %s %d times, want once", name, len(listed[name])))
		}
	}

	for _, rec := range r.journal {
		if rec.Event == state.EventCollector && rec.PID > 0 && stillRuns(rec.PID) {
			problems = append(problems, fmt.Sprintf("B16 state: the collector, pid %d, still runs after finalize", rec.PID))
		}
	}

	return problems
}

// stillRuns says process pid runs a second from now, giving one that has
// just recorded it stopped the time to exit.
func stillRuns(pid int) bool {
	deadline := time.Now().Add(time.Second)

	for unix.Kill(pid, 0) == nil && !zombie(pid) {
		if time.Now().After(deadline) {
			return true
		}

		time.Sleep(pollInterval)
	}

	return false
}

// zombie says pid has exited but isn't reaped yet, as a collector is
// until init, which may be slow to in a container, reaps it.
func zombie(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()

	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// wholeLines counts the lines of out that are line, whole, so a line
// split, or run together with another, doesn't count.
func wholeLines(out, line string) int {
	n := 0

	for l := range strings.Lines(out) {
		if l == line+"\n" {
			n++
		}
	}

	return n
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")

	return line
}
