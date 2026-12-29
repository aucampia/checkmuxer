package spec

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/mattn/go-shellwords"

	"github.com/aucampia/checkmuxer/internal/githubfake"
)

// SweepCase is a `github app` command the fault sweep runs, from a world.
type SweepCase struct {
	// Name names the command and its world.
	Name string
	// Command names the command, which its cases from other worlds share.
	Command string
	// Registers, when set, is the owner type, "User" or "Organization",
	// of the app the command registers for App's owner by the manifest
	// flow; only the steps after the registration are swept.
	Registers string
	// Setup sets the world up and returns the command's arguments after
	// `github app`, which include --apply.
	Setup func(t *testing.T, w *AppWorld) []string
	// App is the app the command acts on.
	App AppIdentity
	// Given are the repositories the command gives the app, which must
	// see credentials they can use once it succeeds.
	Given []string
	// Forgets says the command takes the app out of the App record.
	Forgets bool
	// Exit is what the command exits with without a fault: 0, or 1 in a
	// world it refuses.
	Exit int
	// World changes the world the case starts from.
	World WorldOptions
	// Unseen is a repository that holds one of the app's keys, and that the
	// command can't read, or that its owner's listing leaves out.
	Unseen Unseen
	// Selected is the id of a repository the organization's secret and
	// variables are selected for, which the command doesn't name.
	Selected int64
	// Waits, when set, is where the command waits for the operator, and
	// what they then do. GitHub also changes while it waits, as one of the
	// sweep's faults.
	Waits *Wait
	// secondHost says the world's host is reached only by --hostname, as
	// OnSecondHost makes it.
	secondHost bool
}

// Wait is a command waiting for the operator.
type Wait struct {
	// For matches the stdout that says it waits.
	For *regexp.Regexp
	// Then is what the operator does.
	Then func(t *testing.T, w *AppWorld)
}

// Unseen is a repository a command may fail to see.
type Unseen struct {
	Repo string
	// Unreadable says GitHub refuses to read it, so nothing may change it.
	Unreadable bool
	// Hidden says the refusal is the 404 GitHub answers for a private
	// repository the token can't see.
	Hidden bool
	// Named says the command decides something its key counts for, so a run
	// that succeeds names it, and why when it is unreadable.
	Named bool
}

// onSecondHost ends the name of a case on the second host.
const onSecondHost = ", on a second host"

// The failures the sweep makes at each changing request.
const (
	faultStatus    = "500"
	faultRateLimit = "rate limit"
	faultReadOnly  = "read-only"
	faultMeanwhile = "meanwhile"
)

// sweepDirs are the world's directories whose files the sweep tracks: the
// App record and key files are in them.
var sweepDirs = []string{"data", "downloads", "home", "given"}

// Sweep is the fault sweep of the `github app` commands. It runs each case
// once in its world, on each of the two hosts, recording its changing
// requests to GitHub, any method but GET and HEAD, and the directories it
// writes to on this computer. Then, on the second host, each in a fresh copy
// of the world, it runs the command again failing one of them: each request
// once with a 500 and once as a spent rate limit, and each directory by
// making it read-only. A command that waits for the operator also runs with
// GitHub changed while it waits: each app key secret deleted, and a
// repository added to each organization's selection. After each run it
// checks the rules of every `github app` command, and lists what breaks
// them.
//
// Of a command's worlds that make the same faults and have the same Unseen,
// Selected and Exit, only the first in cases has its faults made, or, under
// -run, the first of those it left in. The runs
// without a fault, in the subtest fault-free, all finish before those of the
// subtest faults start; -run 'TestName//CASE/FAULT' runs one fault.
//
// A run breaking a rule fails the test, unless known names the run and
// the rule, as "CASE | FAULT | RULE", such as "... | 500 at PUT ... | B5",
// with the bug; a run and rule known names that no longer breaks fails it
// too, so the list keeps up with the fixes.
func Sweep(t *testing.T, cases []SweepCase, known map[string]string) {
	t.Helper()

	sweep := newKnownRuns(t, known)
	sweep.faultsOnSecondHost = true

	// The second host's runs without a fault, in the order of cases; nil for
	// one that -run left out or that stopped early.
	free := make([]*faultFree, len(cases))

	// Says -run left in a run without a fault on the second host.
	var ran atomic.Bool

	// The runs without a fault are one group, which returns once all have
	// finished: a case waiting for others inside its own test would hold one
	// of the places -parallel allows, which could leave none for them.
	t.Run("fault-free", func(t *testing.T) {
		for i, c := range cases {
			on := c
			on.Name += onSecondHost
			on.secondHost = true

			t.Run(c.Name, func(t *testing.T) {
				t.Parallel()

				sweep.makes(c.Name, []string{c.Name + " | base"})
				sweep.judge(t, c.Name+" | base", c.faultFree(t).problems)
			})

			t.Run(on.Name, func(t *testing.T) {
				t.Parallel()
				ran.Store(true)

				free[i] = on.faultFree(t)
				sweep.judge(t, on.Name+" | base", free[i].problems)
			})
		}
	})

	swept := sweptFor(free)

	t.Run("faults", func(t *testing.T) {
		// As with the name go test prints for a fault, which would
		// otherwise pass, having run nothing.
		if !ran.Load() {
			t.Fatal("-run left out every run without a fault on the second host, which the faults come from: run one as -run 'TestName//CASE/FAULT'")
		}

		for i, r := range free {
			if r == nil {
				continue
			}

			c := r.c
			runs := []string{c.Name + " | base"}

			if swept[i] == r {
				for _, f := range r.faults {
					runs = append(runs, c.Name+" | "+f.name)
				}
			}

			sweep.makes(c.Name, runs)

			t.Run(c.Name, func(t *testing.T) {
				t.Parallel()

				if swept[i] != r {
					t.Logf("not swept: makes the same faults as %q, which is", swept[i].c.Name)

					return
				}

				for _, f := range r.faults {
					t.Run(f.name, func(t *testing.T) {
						t.Parallel()
						sweep.judge(t, c.Name+" | "+f.name, c.sweepFault(t, f, r.base))
					})
				}
			})
		}
	})
}

// faultFree is a case's run without a fault: the state it left, the faults
// to make, and the rules it breaks.
type faultFree struct {
	c        SweepCase
	base     snapshot
	faults   []fault
	problems []string
}

// sweptFor gives, for each run, the one whose faults stand for its own: the
// first with the same command, faults and checks, itself included.
func sweptFor(runs []*faultFree) []*faultFree {
	out := make([]*faultFree, len(runs))
	first := map[string]*faultFree{}

	for i, r := range runs {
		if r == nil {
			continue
		}

		names := make([]string, 0, len(r.faults))
		for _, f := range r.faults {
			names = append(names, f.name)
		}

		// The order of requests made at once may differ between runs.
		slices.Sort(names)

		key := fmt.Sprintf("%q %q %+v %d %d", cmp.Or(r.c.Command, r.c.Name), names, r.c.Unseen, r.c.Selected, r.c.Exit)
		if first[key] == nil {
			first[key] = r
		}

		out[i] = first[key]
	}

	return out
}

// knownRuns judges a sweep's runs against its known failures, each named
// as "CASE | FAULT | RULE" with its bug.
type knownRuns struct {
	known map[string]string
	// faultsOnSecondHost says only the second host's case makes a fault's
	// run.
	faultsOnSecondHost bool

	mu sync.Mutex
	// made are the runs made, by name, and swept the cases that made
	// theirs; a case -run leaves out makes none.
	made  map[string]bool
	swept map[string]bool
}

// newKnownRuns makes the judge of a sweep's runs, which, once the test
// ends, fails it for each known failure no run of a case swept has the
// name of.
func newKnownRuns(t *testing.T, known map[string]string) *knownRuns {
	t.Helper()

	k := &knownRuns{known: known, made: map[string]bool{}, swept: map[string]bool{}}

	t.Cleanup(func() {
		for _, problem := range k.unmade() {
			t.Error(problem)
		}
	})

	return k
}

// unmade lists the known failures a case that was swept, on either host that
// makes such a run, made no run for.
func (k *knownRuns) unmade() []string {
	k.mu.Lock()
	defer k.mu.Unlock()

	var problems []string

	for _, key := range slices.Sorted(maps.Keys(k.known)) {
		run, _ := splitKnown(key)
		c, fault, _ := strings.Cut(run, " | ")

		// Root makes no read-only fault, as the sweeps' faults say.
		if os.Geteuid() == 0 && strings.HasPrefix(fault, faultReadOnly+" ") {
			continue
		}

		// A known failure is shared by its case's run on each host.
		hosts := []string{c, c + onSecondHost}
		if k.faultsOnSecondHost && fault != "base" {
			hosts = hosts[1:]
		}

		for _, on := range hosts {
			if k.swept[on] && !k.made[on+" | "+fault] {
				problems = append(problems, fmt.Sprintf("%q is listed as a known failure, but no run on %q has that name", key, on))
			}
		}
	}

	return problems
}

// makes says case c makes the runs named.
func (k *knownRuns) makes(c string, runs []string) {
	k.mu.Lock()
	defer k.mu.Unlock()

	for _, run := range runs {
		k.made[run] = true
	}

	k.swept[c] = true
}

// judge fails the test for each rule the run name breaks, by the problems
// it found, each prefixed with its rule, unless it is a known failure; and
// for each known failure of the run that it no longer breaks, so the list
// keeps up with the fixes.
func (k *knownRuns) judge(t *testing.T, name string, problems []string) {
	t.Helper()

	// A case on the second host breaks what it does on the first, so they
	// share their known failures.
	run := strings.Replace(name, onSecondHost+" | ", " | ", 1)

	byRule := map[string][]string{}

	for _, p := range problems {
		rule, _, _ := strings.Cut(p, ":")
		byRule[rule] = append(byRule[rule], p)
	}

	for _, key := range slices.Sorted(maps.Keys(k.known)) {
		knownRun, rule := splitKnown(key)
		if knownRun == run && len(byRule[rule]) == 0 {
			t.Errorf("%q is listed as a known failure (%s), but doesn't break %s now: take it off the list", name, k.known[key], rule)
		}
	}

	for _, rule := range slices.Sorted(maps.Keys(byRule)) {
		if why, ok := k.known[run+" | "+rule]; ok {
			t.Logf("known failure (%s):\n  %s", why, strings.Join(byRule[rule], "\n  "))
		} else {
			t.Errorf("%s breaks %s:\n  %s", name, rule, strings.Join(byRule[rule], "\n  "))
		}
	}
}

// splitKnown splits a known failure's name into its run's and its rule.
func splitKnown(key string) (run, rule string) {
	before, after, ok := strings.CutLast(key, " | ")
	if !ok {
		return key, ""
	}

	return before, after
}

// tagged are problems, each prefixed with the rule it breaks.
func tagged(rule string, problems []string) []string {
	out := make([]string, 0, len(problems))
	for _, p := range problems {
		out = append(out, rule+": "+p)
	}

	return out
}

// fault is one failure the sweep makes.
type fault struct {
	// name says what fails, as in "500 at PUT /repos/o/r/actions/secrets/S".
	name string
	// fail, when set, fails a request.
	fail *githubfake.Failure
	// step is the request fail fails, as its index among the run's
	// requests, or its changing requests for a `github app` command.
	step int
	// dir, when set, is the directory, relative to the world's, made
	// read-only.
	dir string
	// during, when set, is the step of a ReportingCase, from 1, during
	// which the state directory is read-only.
	during int
	// meanwhile, when set, changes GitHub while the command waits.
	meanwhile func(w *AppWorld)
	// added is the repository meanwhile adds to a selection, if it does.
	added int64
}

// faultFree runs the case without a fault, checking the rules.
func (c SweepCase) faultFree(t *testing.T) *faultFree {
	t.Helper()

	w, args := c.world(t)
	before := w.snapshot(t)
	res, waited := c.run(t, w, args, nil)
	base := w.snapshot(t)
	base.exit = res.ExitCode

	if c.Waits != nil && !waited {
		t.Fatalf("without a fault, it never waits for %s", c.Waits.For)
	}

	// A base run that stops early leaves nothing to sweep.
	if res.ExitCode != c.Exit {
		t.Fatalf("without a fault, it exits %d, want %d", res.ExitCode, c.Exit)
	}

	problems := tagged("B8", otherAppsLeftAlone(t, w, c.App, before, base))
	problems = append(problems, tagged("B14", onTheHost(t, w, 0))...)
	problems = append(problems, tagged("B14", hintsOnTheServer(w, res))...)
	problems = append(problems, c.neverNo(t, w, before, base, res)...)
	if res.ExitCode == 0 {
		problems = append(problems, c.succeeded(t, w, before)...)
	} else {
		problems = append(problems, tagged("B4", refusal(before, base, res))...)
	}

	return &faultFree{c: c, base: base, faults: c.faults(w, before, base), problems: problems}
}

// faults are the failures to make, from the base run in w.
func (c SweepCase) faults(w *AppWorld, before, base snapshot) []fault {
	var changing []githubfake.Request

	for _, r := range w.Fake.Requests() {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			changing = append(changing, r)
		}
	}

	from := 0

	if c.Registers != "" {
		for i, r := range changing {
			if strings.HasPrefix(r.Path, "/app-manifests/") {
				from = i + 1
			}
		}
	}

	out := requestFaults(changing, from, true)

	// A read-only directory fails writes in it, but not for root.
	if os.Geteuid() != 0 {
		for _, dir := range base.writtenDirs(before) {
			out = append(out, fault{name: faultReadOnly + " " + dir, dir: dir})
		}
	}

	if c.Waits != nil {
		out = append(out, meanwhileFaults(before.fake)...)
	}

	return out
}

// meanwhileFaults are the changes to GitHub, from how it was, that another
// user can make while a command waits.
func meanwhileFaults(st githubfake.State) []fault {
	var out []fault

	for _, repo := range slices.Sorted(maps.Keys(st.RepoSecrets)) {
		if _, ok := st.RepoSecrets[repo][SecretKey]; ok {
			out = append(out, fault{name: faultMeanwhile + " " + repo + "'s secret is deleted", meanwhile: func(w *AppWorld) {
				w.Fake.DeleteRepoSecret(repo, SecretKey)
			}})
		}
	}

	for _, org := range slices.Sorted(maps.Keys(st.OrgSecrets)) {
		sec, ok := st.OrgSecrets[org][SecretKey]
		if !ok {
			continue
		}

		out = append(out, fault{name: faultMeanwhile + " " + org + "'s secret is deleted", meanwhile: func(w *AppWorld) {
			w.Fake.DeleteOrgSecret(org, SecretKey)
		}})

		for _, id := range orgRepoIDs {
			if sec.Visibility == "selected" && !slices.Contains(sec.Repos, id) {
				out = append(out, fault{name: faultMeanwhile + " a repository is added to " + org + "'s selections", added: id, meanwhile: func(w *AppWorld) {
					w.Select(org, id)
				}})

				break
			}
		}
	}

	return out
}

// requestFaults are the faults at each of reqs from the one at index from:
// a 500 and a spent rate limit. Those of changing requests count only the
// requests that change something, any method but GET and HEAD, as reqs
// then holds them.
func requestFaults(reqs []githubfake.Request, from int, changing bool) []fault {
	var out []fault

	times := map[string]int{}

	for k := from; k < len(reqs); k++ {
		r := reqs[k]
		at := r.Method + " " + r.Path

		times[at]++
		if times[at] > 1 {
			at += fmt.Sprintf(" #%d", times[at])
		}

		out = append(out,
			fault{name: faultStatus + " at " + at, step: k, fail: &githubfake.Failure{
				Changing: changing, After: k, Times: 1, Status: http.StatusInternalServerError, Body: "Internal Server Error",
			}},
			fault{name: faultRateLimit + " at " + at, step: k, fail: &githubfake.Failure{
				Changing: changing, After: k, Times: 1, Status: http.StatusForbidden,
				Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour,
			}})
	}

	return out
}

// sweepFault runs the command in a fresh world, failing f, and returns the
// rules it breaks.
func (c SweepCase) sweepFault(t *testing.T, f fault, base snapshot) []string {
	t.Helper()

	w, args := c.world(t)
	before := w.snapshot(t)

	// What was on this computer when the rate limit hit, taken in the
	// fake's handler goroutine.
	var (
		atLimitMu  sync.Mutex
		atLimit    map[string]string
		atLimitErr error
	)

	switch {
	case f.fail != nil:
		fail := *f.fail
		if fail.ResetIn > 0 {
			fail.OnFail = func() {
				files, _, err := w.files()

				atLimitMu.Lock()
				defer atLimitMu.Unlock()

				atLimit, atLimitErr = files, err
			}
		}

		w.Fake.Fail(fail)
	case f.dir != "":
		dir := filepath.Join(w.dir, f.dir)
		chmod(t, dir, 0o500)
		t.Cleanup(func() { chmod(t, dir, 0o700) })
	}

	// What GitHub held once it changed meanwhile is what the run is
	// judged from.
	var meanwhile func()

	if f.meanwhile != nil {
		meanwhile = func() {
			f.meanwhile(w)
			before = w.snapshot(t)
		}
	}

	res, waited := c.run(t, w, args, meanwhile)

	if f.meanwhile != nil && !waited {
		t.Fatalf("it never waits for %s", c.Waits.For)
	}

	if f.dir != "" {
		chmod(t, filepath.Join(w.dir, f.dir), 0o700)
	}

	after := w.snapshot(t)

	var problems []string

	problems = append(problems, tagged("B2", fingerprintsHeld(before, after, res))...)
	problems = append(problems, tagged("B3", keysKept(before, after, base, res))...)
	problems = append(problems, tagged("B8", otherAppsLeftAlone(t, w, c.App, before, after))...)
	problems = append(problems, c.neverNo(t, w, before, after, res)...)
	problems = append(problems, tagged("B12", f.keptSelected(before, after))...)

	// It exits 0 when done and 1 when it fails; anything else, such as a
	// crash, is neither.
	if res.ExitCode != 0 && res.ExitCode != 1 {
		problems = append(problems, fmt.Sprintf("exit: exits %d after the fault, want 0 or 1", res.ExitCode))
	}

	if res.ExitCode != 0 {
		problems = append(problems, tagged("B4", refusal(before, after, res))...)
	}

	if f.fail != nil && f.fail.ResetIn > 0 {
		problems = append(problems, tagged("B1", stoppedAtRateLimit(w, f, res))...)

		atLimitMu.Lock()
		files, err := atLimit, atLimitErr
		atLimitMu.Unlock()

		if err != nil {
			t.Fatal(err)
		}

		problems = append(problems, tagged("B1", keptStillAtRateLimit(w, files, after.files, res))...)
	}

	problems = append(problems, tagged("B14", onTheHost(t, w, 0))...)
	problems = append(problems, tagged("B14", hintsOnTheServer(w, res))...)
	ran := len(w.GHRuns(t))

	if res.ExitCode == 0 {
		// Another user's change leaves another end state than the base
		// run's.
		if f.meanwhile != nil {
			return append(problems, c.succeeded(t, w, before)...)
		}

		return append(problems, c.finished(t, w, before, after, base, "exits 0 despite the fault")...)
	}

	// Running it again, the command the output names or the same one,
	// from outside any repository, finishes the job, on the same host.
	// The command the output names is run as it is printed, with nothing
	// in the environment to tell it the host or the data directory.
	next, named := c.suggestedArgs(res)

	var again Result

	if named {
		problems = append(problems, tagged("B14", sameServer(w, next))...)
		again, _ = c.run(t, w.Bare(t), next, nil)
		problems = append(problems, tagged("B14", bareHomeUntouched(t, w))...)
	} else {
		again, _ = c.run(t, w.Elsewhere(t), args, nil)
	}

	end := w.snapshot(t)

	problems = append(problems, tagged("B14", onTheHost(t, w, ran))...)

	// Running it again mustn't touch another app's credentials either.
	problems = append(problems, tagged("B8", otherAppsLeftAlone(t, w, c.App, before, end))...)
	problems = append(problems, c.neverNo(t, w, before, end, again)...)
	problems = append(problems, tagged("B12", f.keptSelected(before, end))...)

	// Running it again may rightly refuse what another user changed.
	if f.meanwhile != nil {
		problems = append(problems, tagged("B2", fingerprintsHeld(before, end, again))...)
		if again.ExitCode == 0 {
			problems = append(problems, c.succeeded(t, w, before)...)
		}

		return problems
	}

	if again.ExitCode != base.exit {
		return append(problems, fmt.Sprintf("B5: running it again exits %d, not %d as without the fault:\n%s",
			again.ExitCode, base.exit, indent(again.Stdout+again.Stderr)))
	}

	return append(problems, c.finished(t, w, before, end, base, "running it again exits 0")...)
}

// keptSelected checks the repository another user added to a selection
// meanwhile stays in it.
func (f fault) keptSelected(before, after snapshot) []string {
	if f.added == 0 {
		return nil
	}

	return stillSelected(before.fake, after.fake, f.added)
}

// finished checks a run that exited 0 after a fault, as how says, left the
// same state as the base run, and the rules of a command that succeeds.
func (c SweepCase) finished(t *testing.T, w *AppWorld, before, got, base snapshot, how string) []string {
	t.Helper()

	var problems []string
	if base.exit == 0 {
		problems = c.succeeded(t, w, before)
	}

	if d := diffLines(base.lines(), got.lines()); d != "" {
		problems = append(problems, "B5: "+how+", but the end state isn't the one a run without the fault leaves:\n"+indent(d))
	}

	return problems
}

// succeeded checks the rules of a command that exits 0, from a world that
// was as before. A repository holding another app's credentials isn't
// given the app.
func (c SweepCase) succeeded(t *testing.T, w *AppWorld, before snapshot) []string {
	t.Helper()

	var problems []string

	others := otherAppsHolders(c.App, before)

	for _, repo := range c.Given {
		if !others[repo] {
			problems = append(problems, tagged("B7", w.CredsProblems(repo, c.App))...)
		}
	}

	if !c.Forgets {
		problems = append(problems, tagged("B9", w.RecordProblems(t, c.App))...)
	}

	return problems
}

// neverNo checks "Couldn't tell is never no" (B11) and "A selection changes
// only by the repositories named" (B12) after a run that printed res, from a
// world that was as before.
func (c SweepCase) neverNo(t *testing.T, w *AppWorld, before, after snapshot, res Result) []string {
	t.Helper()

	problems := tagged("B11", heldNotOrphaned(t, w, after, res))

	if u := c.Unseen; u.Repo != "" {
		if u.Unreadable && !slices.Equal(credLines(before.fake, u.Repo), credLines(after.fake, u.Repo)) {
			problems = append(problems, "B11: changed "+u.Repo+", which can't be read")
		}

		if u.Named && res.ExitCode == 0 && !names(res, u) {
			problems = append(problems, "B11: doesn't name "+u.Repo+", and why it can't be read:\n"+indent(res.Stdout+res.Stderr))
		}
	}

	if c.Selected != 0 {
		problems = append(problems, tagged("B12", stillSelected(before.fake, after.fake, c.Selected))...)
	}

	return problems
}

// orgRepoIDs are the ids of AppOrg's repositories, in the order a mid-wait
// fault picks one that is in no selection.
var orgRepoIDs = []int64{202, 201}

// names says whether a line of the output names u's repository, with why it
// couldn't be read when it is unreadable.
func names(res Result, u Unseen) bool {
	why := unreadableBody
	if u.Hidden {
		why = "a private repository the token can't see"
	}

	for line := range strings.Lines(res.Stdout + res.Stderr) {
		if strings.Contains(line, u.Repo) && (!u.Unreadable || strings.Contains(line, why)) {
			return true
		}
	}

	return false
}

// calledOrphaned are what the output says of a key, by its fingerprint,
// that calls it orphaned or has it deleted.
var calledOrphaned = []string{
	"the key %s is now held by nothing",
	"the key %s is orphaned",
	"Dropping the orphaned key %s",
	"delete the key %s there",
	"marking the key %s orphaned",
	"dropping the key %s",
}

// heldNotOrphaned checks no key any secret on GitHub still holds is
// recorded as orphaned, or said to be, or to be deleted.
func heldNotOrphaned(t *testing.T, w *AppWorld, after snapshot, res Result) []string {
	t.Helper()

	held := map[string]string{}

	for repo, secrets := range after.fake.RepoSecrets {
		if fp, ok := PEMFingerprint(secrets[SecretKey]); ok {
			held[fp] = repo
		}
	}

	for org, secrets := range after.fake.OrgSecrets {
		if fp, ok := PEMFingerprint(secrets[SecretKey].Value); ok {
			held[fp] = org
		}
	}

	var problems []string

	for fp, holder := range held {
		for _, says := range calledOrphaned {
			if line := fmt.Sprintf(says, fp); strings.Contains(res.Stdout+res.Stderr, line) {
				problems = append(problems, fmt.Sprintf("says %q, but %s holds it", line, holder))
			}
		}

		for _, a := range w.Record(t) {
			for _, k := range a.Keys {
				if a.ServerURL == AppServer && k.Fingerprint == fp && k.Orphaned {
					problems = append(problems, fmt.Sprintf("records the key %s as orphaned, but %s holds it", fp, holder))
				}
			}
		}
	}

	slices.Sort(problems)

	return problems
}

// stillSelected checks each of the organization's secrets and variables
// selected for the repository id, and still selected, keeps it.
func stillSelected(before, after githubfake.State, id int64) []string {
	var problems []string

	check := func(org, kind string, was, is map[string]githubfake.OrgItem) {
		for name, b := range was {
			a, ok := is[name]
			if ok && a.Visibility == "selected" && slices.Contains(b.Repos, id) && !slices.Contains(a.Repos, id) {
				problems = append(problems, fmt.Sprintf("took repository %d off %s's %s %s", id, org, kind, name))
			}
		}
	}

	for org, items := range before.OrgSecrets {
		check(org, "secret", items, after.OrgSecrets[org])
	}

	for org, items := range before.OrgVars {
		check(org, "variable", items, after.OrgVars[org])
	}

	slices.Sort(problems)

	return problems
}

// world makes a fresh copy of the case's world.
func (c SweepCase) world(t *testing.T) (*AppWorld, []string) {
	t.Helper()

	var w *AppWorld
	if c.Registers != "" {
		w = NewRegistrationWorld(t, c.App.Owner, c.Registers)
	} else {
		w = NewAppWorld(t, c.World)
	}

	// The keys directory and the record's lock file are there from the
	// start, so a read-only directory fails the record's and keys' writes
	// rather than taking the lock or making the directory.
	keys := filepath.Join(w.DataDir(), "keys", AppHost)
	if err := os.MkdirAll(keys, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(w.RecordPath()+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}

	args := c.Setup(t, w)
	if c.secondHost {
		args = w.OnSecondHost(args)
	}

	return w, args
}

// run runs the command with args in w, logging what it printed. When it
// waits for the operator, meanwhile, if set, is called, and then what the
// operator does; waited says whether it did.
func (c SweepCase) run(t *testing.T, w *AppWorld, args []string, meanwhile func()) (res Result, waited bool) {
	t.Helper()

	switch {
	case c.Registers != "" && len(args) > 0 && (args[0] == "create" || args[0] == "setup"):
		res = w.RegisterOrEnd(t, args...)
	case c.Waits != nil:
		proc := w.StartApp(t, args...)

		if waited = proc.WaitForStdoutOrExit(t, c.Waits.For); waited {
			if meanwhile != nil {
				meanwhile()
			}

			c.Waits.Then(t, w)
		}

		res = proc.Wait()
	default:
		res = w.App(t, args...)
	}

	t.Logf("github app %s: exit %d\n%s", strings.Join(args, " "), res.ExitCode, indent(res.Stdout+res.Stderr))

	// A command killed for hanging didn't refuse or fail.
	if res.TimedOut {
		t.Fatalf("github app %s hung, and was killed", strings.Join(args, " "))
	}

	return res, waited
}

// hintsIn are the arguments, after `github app`, of each command a line
// prints in backquotes or on a line of its own, as a shell takes them: the
// executable can be quoted, and so can a path with a backquote.
func hintsIn(line string) [][]string {
	line = strings.TrimRight(line, "\r\n")
	starts := []int{}

	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		starts = append(starts, 0)
	}

	for i, ch := range line {
		if ch == '`' {
			starts = append(starts, i+1)
		}
	}

	var (
		out  [][]string
		next int
	)

	for _, start := range starts {
		// A backquote inside a command found isn't the start of another.
		if start < next {
			continue
		}

		end := spanEnd(line[start:])

		// Words a shell can't split aren't a command.
		words, err := shellwords.Parse(line[start : start+end])
		if err != nil {
			continue
		}

		if len(words) > 3 && path.Base(words[0]) == "checkmuxer" && words[1] == "github" && words[2] == "app" {
			out = append(out, words[3:])
			next = start + end
		}
	}

	return out
}

// printedHints are the arguments of every `github app` command the output
// prints, whether it is to be run or not.
func printedHints(res Result) [][]string {
	var out [][]string

	for _, text := range []string{res.Stderr, res.Stdout} {
		for line := range strings.Lines(text) {
			out = append(out, hintsIn(line)...)
		}
	}

	return out
}

// hintsOnTheServer checks "Suggested commands act on the same server"
// (B14) of every command the output prints, not only the one that is run
// next.
func hintsOnTheServer(w *AppWorld, res Result) []string {
	var problems []string

	for _, hint := range printedHints(res) {
		problems = append(problems, sameServer(w, hint)...)
	}

	return slices.Compact(slices.Sorted(slices.Values(problems)))
}

// suggestedWords are the arguments of a command that makes changes, which
// a line suggests.
func suggestedWords(line string) ([]string, bool) {
	for _, hint := range hintsIn(line) {
		if slices.Contains(hint, "--apply") {
			return hint, true
		}
	}

	return nil, false
}

// nextArgs are the arguments of the command a failed run's output names to
// finish the job, or else of the same command.
func (c SweepCase) nextArgs(res Result, args []string) []string {
	if next, ok := c.suggestedArgs(res); ok {
		return next
	}

	return args
}

// suggestedArgs are the arguments of the command a failed run's output
// names to finish the job, and whether it names one, which it does even
// when they are those of the run. A command named for after a required
// user action isn't one.
func (c SweepCase) suggestedArgs(res Result) ([]string, bool) {
	for _, out := range []string{res.Stderr, res.Stdout} {
		afterAction := false

		for line := range strings.Lines(out) {
			if strings.TrimSpace(line) == "" {
				continue
			}

			if words, ok := suggestedWords(line); ok && !afterAction && !strings.Contains(line, requiredAction) {
				return words, true
			}

			afterAction = strings.HasPrefix(line, requiredAction)
		}
	}

	return nil, false
}

const requiredAction = "Required user action:"

// spanEnd is where the shell words at the start of text end: at a
// backquote that isn't in single quotes or escaped.
func spanEnd(text string) int {
	quoted := false

	for i := 0; i < len(text); i++ {
		switch ch := text[i]; {
		case quoted:
			quoted = ch != '\''
		case ch == '\'':
			quoted = true
		case ch == '\\':
			i++
		case ch == '`':
			return i
		}
	}

	return len(text)
}

// onTheHost checks "Suggested commands act on the same server" (B14):
// every gh command the world's runs made, from the one numbered from on,
// went to the world's host, the one --hostname names or else GH_HOST, but
// `gh auth status` without --hostname, which looks for the host.
func onTheHost(t *testing.T, w *AppWorld, from int) []string {
	t.Helper()

	var problems []string

	for _, r := range w.GHRuns(t)[from:] {
		host, named := r.GHHost, false

		for i, a := range r.Args[:max(len(r.Args)-1, 0)] {
			if a == "--hostname" || a == "-h" {
				host, named = r.Args[i+1], true
			}
		}

		if !named && strings.HasPrefix(r.Line(), "gh auth status") {
			continue
		}

		if host != AppHost {
			problems = append(problems, fmt.Sprintf("%s ran against %q, not %s", r.Line(), host, AppHost))
		}
	}

	return problems
}

// bareHomeUntouched checks that a command run with nothing but its own
// words to go by left the HOME it was given empty, and so didn't act on the
// default data directory instead of the world's.
func bareHomeUntouched(t *testing.T, w *AppWorld) []string {
	t.Helper()

	var problems []string

	err := filepath.WalkDir(w.BareHome(), func(path string, _ fs.DirEntry, err error) error {
		if err == nil && path != w.BareHome() {
			problems = append(problems, fmt.Sprintf("running the suggested command as printed wrote %s, outside the world's data directory", path))
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return problems
}

// sameServer checks that a suggested command's arguments name the world's
// host and data directory, which the run's own environment may not give.
func sameServer(w *AppWorld, args []string) []string {
	var problems []string

	for flag, want := range map[string]string{"--hostname": AppHost, "--data-dir": w.DataDir()} {
		got := ""

		for i, a := range args[:max(len(args)-1, 0)] {
			if a == flag {
				got = args[i+1]
			}
		}

		if got != want {
			problems = append(problems, fmt.Sprintf("the suggested command %q has %s %q, not %q", strings.Join(args, " "), flag, got, want))
		}
	}

	slices.Sort(problems)

	return problems
}

// stoppedAtRateLimit checks "A rate limit stops the session" (B1): the
// command exits 1, saying so, with no request to GitHub after the one the
// rate limit answered.
func stoppedAtRateLimit(w *AppWorld, f fault, res Result) []string {
	var problems []string

	if res.ExitCode != 1 {
		problems = append(problems, fmt.Sprintf("exits %d after a rate limit, want 1", res.ExitCode))
	}

	if !strings.Contains(res.Stderr, "rate limit") {
		problems = append(problems, "doesn't say it stopped for a rate limit:\n"+indent(res.Stderr))
	}

	reqs := w.Fake.Requests()
	k := -1

	for i, r := range reqs {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			continue
		}

		k++
		if k == f.step {
			for _, after := range reqs[i+1:] {
				problems = append(problems, fmt.Sprintf("GitHub got %s %s after the rate limit", after.Method, after.Path))
			}

			return problems
		}
	}

	return append(problems, "the run made no request for the rate limit to answer")
}

// keptStillAtRateLimit checks a run a rate limit stopped changed nothing
// on this computer after it, from the files at the limit to those after,
// but for saving the App record and writing a key to a file the output
// names.
func keptStillAtRateLimit(w *AppWorld, atLimit, after map[string]string, res Result) []string {
	if atLimit == nil {
		return nil
	}

	out := res.Stdout + res.Stderr

	var problems []string

	paths := maps.Clone(atLimit)
	maps.Copy(paths, after)

	for _, path := range slices.Sorted(maps.Keys(paths)) {
		was, now := atLimit[path], after[path]

		switch {
		case was == now, filepath.Join(w.dir, path) == w.RecordPath():
		case strings.Contains(now, " key ") && strings.Contains(out, filepath.Join(w.dir, path)):
		case now == "":
			problems = append(problems, "deleted "+path+" after the rate limit")
		default:
			problems = append(problems, "changed "+path+" after the rate limit")
		}
	}

	return problems
}

// refusal checks "A refusal changes nothing" (B4) for a run that exited 1:
// it says "Stopped before changing anything" only when nothing changed,
// and lists what it did when something did.
func refusal(before, after snapshot, res Result) []string {
	changed := diffLines(before.lines(), after.lines())

	switch {
	case changed != "" && strings.Contains(res.Stderr, "Stopped before changing anything"):
		return []string{"says it stopped before changing anything, but changed:\n" + indent(changed)}
	case changed != "" && !listsDone(res.Stderr):
		return []string{"changed something, but doesn't list what it did:\n" + indent(changed) + "\n  stderr:\n" + indent(res.Stderr)}
	}

	return nil
}

// listsDone says whether out says it stopped part way, listing at least
// one step under "Done:" or "Partly done:".
func listsDone(out string) bool {
	_, report, ok := strings.Cut(out, "Stopped part way.")
	if !ok {
		return false
	}

	inDone := false

	for line := range strings.Lines(report) {
		switch line = strings.TrimRight(line, "\n"); {
		case line == "Done:" || line == "Partly done:":
			inDone = true
		case strings.HasPrefix(line, "  - "):
			if inDone {
				return true
			}
		default:
			inDone = false
		}
	}

	return false
}

// fingerprintsHeld checks "A fingerprint variable never names a key its
// secret doesn't hold, unless the output says so" (B2), for each holder
// the run left that way.
func fingerprintsHeld(before, after snapshot, res Result) []string {
	was := mismatches(before.fake)
	out := res.Stdout + res.Stderr

	var problems []string

	for holder, why := range mismatches(after.fake) {
		if was[holder] == why {
			continue
		}

		if namesFix(out, holder, after.fake) {
			continue
		}

		problems = append(problems, why)
	}

	slices.Sort(problems)

	return problems
}

// mismatches are the holders whose fingerprint variable doesn't name the
// key in their secret, each with how.
func mismatches(st githubfake.State) map[string]string {
	out := map[string]string{}

	check := func(holder, fp string, hasFP bool, secret string, hasSecret bool) {
		if !hasFP {
			return
		}

		got, ok := PEMFingerprint(secret)

		switch {
		case !hasSecret:
			out[holder] = fmt.Sprintf("%s's %s names %s, but it has no %s", holder, VarFingerprint, fp, SecretKey)
		case !ok:
			out[holder] = fmt.Sprintf("%s's %s names %s, but its %s isn't a key", holder, VarFingerprint, fp, SecretKey)
		case got != fp:
			out[holder] = fmt.Sprintf("%s's %s names %s, but its %s holds %s", holder, VarFingerprint, fp, SecretKey, got)
		}
	}

	for repo, vars := range st.RepoVars {
		fp, hasFP := vars[VarFingerprint]
		secret, hasSecret := st.RepoSecrets[repo][SecretKey]
		check(repo, fp, hasFP, secret, hasSecret)
	}

	for org, vars := range st.OrgVars {
		fp, hasFP := vars[VarFingerprint]
		secret, hasSecret := st.OrgSecrets[org][SecretKey]
		check(org, fp.Value, hasFP, secret.Value, hasSecret)
	}

	return out
}

// heldKey is the fingerprint of the key in holder's secret.
// namesFix says whether a line of out names holder and the fingerprint to
// set, that of the key holder's secret holds; when it holds none, there is
// none to set, and naming holder is enough.
func namesFix(out, holder string, st githubfake.State) bool {
	want, _ := heldKey(st, holder)

	// The holder's whole name, not one that starts or ends with it, as
	// acme/api does acme.
	name := regexp.MustCompile(`(^|[^\w./-])` + regexp.QuoteMeta(holder) + `($|[^\w./-])`)

	for line := range strings.Lines(out) {
		if name.MatchString(line) && strings.Contains(line, want) {
			return true
		}
	}

	return false
}

func heldKey(st githubfake.State, holder string) (string, bool) {
	if secret, ok := st.RepoSecrets[holder][SecretKey]; ok {
		return PEMFingerprint(secret)
	}

	if secret, ok := st.OrgSecrets[holder][SecretKey]; ok {
		return PEMFingerprint(secret.Value)
	}

	return "", false
}

// keysKept checks "No key is lost" (B3): each key a secret or a file held
// before the run, and that the run without the fault keeps, is still held
// by one, or is in a file the output names.
func keysKept(before, after, base snapshot, res Result) []string {
	held := after.keys()
	kept := base.keys()

	for _, path := range pemPath.FindAllString(res.Stdout+res.Stderr, -1) {
		if data, err := os.ReadFile(path); err == nil {
			if fp, ok := PEMFingerprint(string(data)); ok {
				held[fp] = append(held[fp], path)
			}
		}
	}

	var problems []string

	for fp, places := range before.keys() {
		if len(held[fp]) == 0 && len(kept[fp]) > 0 {
			problems = append(problems, fmt.Sprintf("lost the key %s, which %s held", fp, strings.Join(places, " and ")))
		}
	}

	slices.Sort(problems)

	return problems
}

var pemPath = regexp.MustCompile(`/[^\s'"` + "`" + `]+\.pem`)

// otherAppsLeftAlone checks "Another app's credentials are left alone"
// (B8): a holder whose id or client id variable names another app keeps
// its credentials as they were, and isn't recorded as a holder.
func otherAppsLeftAlone(t *testing.T, w *AppWorld, app AppIdentity, before, after snapshot) []string {
	t.Helper()

	var problems []string

	for holder := range otherAppsHolders(app, before) {
		if !slices.Equal(credLines(before.fake, holder), credLines(after.fake, holder)) {
			problems = append(problems, fmt.Sprintf("changed %s, which holds another app's credentials", holder))
		}

		for _, a := range w.Record(t) {
			// Another app's entry may hold it.
			if a.ServerURL != AppServer || a.Owner != app.Owner {
				continue
			}

			for _, k := range a.Keys {
				if slices.Contains(k.Holders, holder) {
					problems = append(problems, fmt.Sprintf("recorded %s, which holds another app's credentials, as a holder", holder))
				}
			}
		}
	}

	slices.Sort(problems)

	return problems
}

// otherAppsHolders are the repositories and organizations whose own id or
// client id variable names another app than app.
func otherAppsHolders(app AppIdentity, s snapshot) map[string]bool {
	others := map[string]bool{}

	names := func(vars map[string]string) bool {
		id, hasID := vars[VarID]
		clientID, hasClientID := vars[VarClientID]

		return (hasID && id != strconv.FormatInt(app.ID, 10)) || (hasClientID && clientID != app.ClientID)
	}

	for repo, vars := range s.fake.RepoVars {
		if names(vars) {
			others[repo] = true
		}
	}

	for org, items := range s.fake.OrgVars {
		vars := map[string]string{}
		for name, it := range items {
			vars[name] = it.Value
		}

		if names(vars) {
			others[org] = true
		}
	}

	return others
}

// credLines are holder's own credentials, as State.Lines shows them.
func credLines(st githubfake.State, holder string) []string {
	var out []string

	for _, l := range st.Lines() {
		if strings.Contains(l, " "+holder+" CHECKMUXER_APP_") {
			out = append(out, l)
		}
	}

	return out
}

// snapshot is a world's state: GitHub's, and the files in its directories.
type snapshot struct {
	fake githubfake.State
	// files are the tracked files, by path relative to the world's
	// directory, each with its mode and content, a key's by its
	// fingerprint.
	files map[string]string
	// inodes are the tracked files' inode numbers, by path, so that a
	// file rewritten the same, as by a rename over it, still counts as
	// written.
	inodes map[string]uint64
	// exit is the base run's exit code, in its snapshot.
	exit int
}

func (w *AppWorld) snapshot(t *testing.T) snapshot {
	t.Helper()

	files, inodes, err := w.files()
	if err != nil {
		t.Fatal(err)
	}

	return snapshot{fake: w.Fake.State(), files: files, inodes: inodes}
}

// files are the world's files, by path, each as its mode and content, with
// a key as its fingerprint, and their inode numbers.
func (w *AppWorld) files() (map[string]string, map[string]uint64, error) {
	out := map[string]string{}
	inodes := map[string]uint64{}

	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()

	files := root.FS()

	for _, d := range sweepDirs {
		err := fs.WalkDir(files, d, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || strings.HasSuffix(path, ".lock") {
				return err
			}

			info, err := e.Info()
			if err != nil {
				return err
			}

			data, err := fs.ReadFile(files, path)
			if err != nil {
				return err
			}

			content := strings.ReplaceAll(string(data), w.dir, "$WORLD")
			if fp, ok := PEMFingerprint(content); ok {
				content = "key " + fp
			}

			out[path] = fmt.Sprintf("%v %s", info.Mode().Perm(), content)

			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				inodes[path] = st.Ino
			}

			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}

	return out, inodes, nil
}

// lines are the snapshot one item a line, in order.
func (s snapshot) lines() []string {
	out := s.fake.Lines()

	for _, path := range slices.Sorted(maps.Keys(s.files)) {
		for l := range strings.Lines(s.files[path]) {
			out = append(out, "file "+path+": "+strings.TrimSuffix(l, "\n"))
		}
	}

	return out
}

// keys are the places that hold each key, by fingerprint.
func (s snapshot) keys() map[string][]string {
	out := map[string][]string{}

	for repo, secrets := range s.fake.RepoSecrets {
		if fp, ok := PEMFingerprint(secrets[SecretKey]); ok {
			out[fp] = append(out[fp], repo+"'s secret")
		}
	}

	for org, secrets := range s.fake.OrgSecrets {
		if fp, ok := PEMFingerprint(secrets[SecretKey].Value); ok {
			out[fp] = append(out[fp], org+"'s secret")
		}
	}

	for path, content := range s.files {
		if _, fp, ok := strings.Cut(content, " key "); ok {
			out[fp] = append(out[fp], path)
		}
	}

	return out
}

// writtenDirs are the directories, relative to the world's, whose files
// differ from before's, or were written anew the same.
func (s snapshot) writtenDirs(before snapshot) []string {
	dirs := map[string]bool{}

	for _, path := range slices.Concat(slices.Collect(maps.Keys(s.files)), slices.Collect(maps.Keys(before.files))) {
		if s.files[path] != before.files[path] || s.inodes[path] != before.inodes[path] {
			dirs[filepath.Dir(path)] = true
		}
	}

	return slices.Sorted(maps.Keys(dirs))
}

// diffLines is a's lines not in their longest common sequence with b's,
// with -, and b's, with +, in order; empty when they are the same. Order
// counts, so a file whose lines swap places differs.
func diffLines(a, b []string) string {
	// common[i][j] is the length of the longest common sequence of a[i:]
	// and b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}

	for i, v := range slices.Backward(a) {
		for j := len(b) - 1; j >= 0; j-- {
			if v == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}

	var out []string

	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j == len(b) || (i < len(a) && common[i+1][j] >= common[i][j+1]):
			out = append(out, "- "+a[i])
			i++
		default:
			out = append(out, "+ "+b[j])
			j++
		}
	}

	return strings.Join(out, "\n")
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    ")
}

func chmod(t *testing.T, path string, mode os.FileMode) {
	t.Helper()

	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
