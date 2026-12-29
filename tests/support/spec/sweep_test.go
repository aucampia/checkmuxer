package spec

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
)

// The sweep's checks, each shown catching the case it is for.

func TestSweepChecksCatchALostKey(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	w.SetRepoCreds(t, UserRepo, UserAppID, UserAppSlug, UserAppClientID, w.Keys[2])
	before := w.snapshot(t)

	w.Fake.SetRepoSecret(UserRepo, SecretKey, "gone")
	after := w.snapshot(t)

	if got := keysKept(before, after, before, Result{}); len(got) != 1 || !strings.Contains(got[0], "lost the key") {
		t.Errorf("keysKept = %v, want the key lost", got)
	}

	// A key the run without the fault drops too isn't lost.
	if got := keysKept(before, after, after, Result{}); len(got) != 0 {
		t.Errorf("keysKept = %v, want none", got)
	}

	// Nor is one in a file the output names.
	path := w.WriteKey(t, "kept.pem", w.Keys[2])
	if got := keysKept(before, after, before, Result{Stderr: "it is in " + path + ", so it isn't lost"}); len(got) != 0 {
		t.Errorf("keysKept = %v, want none", got)
	}
}

func TestSweepChecksCatchAFingerprintThatNamesAnotherKey(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	w.SetRepoCreds(t, UserRepo, UserAppID, UserAppSlug, UserAppClientID, w.Keys[0])
	before := w.snapshot(t)

	w.Fake.SetRepoSecret(UserRepo, SecretKey, w.Keys[2].KeyPEM)
	after := w.snapshot(t)

	if got := fingerprintsHeld(before, after, Result{}); len(got) != 1 || !strings.Contains(got[0], UserRepo) {
		t.Errorf("fingerprintsHeld = %v, want %s named", got, UserRepo)
	}

	// Unless the output names the holder and the fingerprint to set.
	out := Result{Stderr: UserRepo + " keeps " + Fingerprint(t, w.Keys[2])}
	if got := fingerprintsHeld(before, after, out); len(got) != 0 {
		t.Errorf("fingerprintsHeld = %v, want none", got)
	}

	// The holder's whole name: another repository's that starts with it,
	// or its organization's alone, doesn't name it.
	fp := Fingerprint(t, w.Keys[2])
	for _, other := range []string{UserRepo + "-extra", "x" + UserRepo, AppUser} {
		if got := fingerprintsHeld(before, after, Result{Stderr: other + " keeps " + fp}); len(got) != 1 {
			t.Errorf("fingerprintsHeld = %v, want one, for %s named", got, other)
		}
	}

	if got := fingerprintsHeld(before, after, Result{Stderr: "set " + UserRepo + "'s fingerprint to " + fp}); len(got) != 0 {
		t.Errorf("fingerprintsHeld = %v, want none", got)
	}

	// On one line: the two apart don't say what to set where.
	apart := Result{Stderr: "Partly done:\n  - " + UserRepo + "\nThe key " + Fingerprint(t, w.Keys[2]) + " is stored.\n"}
	if got := fingerprintsHeld(before, after, apart); len(got) != 1 {
		t.Errorf("fingerprintsHeld = %v, want one", got)
	}

	// Nor one out of step from the start.
	if got := fingerprintsHeld(after, after, Result{}); len(got) != 0 {
		t.Errorf("fingerprintsHeld = %v, want none", got)
	}
}

func TestSweepChecksCatchAChangeToAnotherAppsCredentials(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	w.SetRepoCreds(t, UserSite, 9, "other", "Iv23other", w.Keys[3])
	before := w.snapshot(t)

	w.Fake.DeleteRepoVariable(UserSite, VarSlug)
	w.WriteRecord(t, AppRecord(AppUser, "user", UserAppID, UserAppSlug, UserAppClientID, "none", "",
		KeyRecord{FP: Fingerprint(t, w.Keys[3]), Holders: []string{UserSite}}))

	got := otherAppsLeftAlone(t, w, UserApp, before, w.snapshot(t))
	if len(got) != 2 || !strings.Contains(got[0], "changed "+UserSite) || !strings.Contains(got[1], "recorded "+UserSite) {
		t.Errorf("otherAppsLeftAlone = %v, want %s changed and recorded", got, UserSite)
	}

	// Recorded as a holder of another owner's app is that app's business.
	w.WriteRecord(t, AppRecord(AppOrg, "organization", OrgAppID, OrgAppSlug, OrgAppClientID, "none", "",
		KeyRecord{FP: Fingerprint(t, w.Keys[3]), Holders: []string{UserSite}}))
	w.Fake.SetRepoVariable(UserSite, VarSlug, "other")

	if got := otherAppsLeftAlone(t, w, UserApp, before, w.snapshot(t)); len(got) != 0 {
		t.Errorf("otherAppsLeftAlone = %v, want none", got)
	}
}

func TestSweepChecksCatchARefusalThatSaysItChangedNothing(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	before := w.snapshot(t)

	w.Fake.SetRepoVariable(UserRepo, VarID, "11")
	after := w.snapshot(t)

	if got := refusal(before, after, Result{Stderr: "Stopped before changing anything."}); len(got) != 1 {
		t.Errorf("refusal = %v, want one", got)
	}

	if got := refusal(before, after, Result{Stderr: "checkmuxer: failed"}); len(got) != 1 {
		t.Errorf("refusal = %v, want one", got)
	}

	// Stopping part way lists at least a step done.
	if got := refusal(before, after, Result{Stderr: "Stopped part way.\nDone:\nNot done:\n  - record it\n"}); len(got) != 1 {
		t.Errorf("refusal = %v, want one", got)
	}

	for _, done := range []string{"Done:\n  - set it\n", "Partly done:\n  - set it\nNot done:\n  - record it\n"} {
		if got := refusal(before, after, Result{Stderr: "Stopped part way.\n" + done}); len(got) != 0 {
			t.Errorf("refusal = %v, want none, for %q", got, done)
		}
	}

	if got := refusal(before, before, Result{Stderr: "Stopped before changing anything."}); len(got) != 0 {
		t.Errorf("refusal = %v, want none", got)
	}
}

func TestCredsProblemsSaysWhatKeepsARepositoryFromTheApp(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	w.SetRepoCreds(t, UserRepo, UserAppID, UserAppSlug, UserAppClientID, w.Keys[0])

	// The app's installation selects another repository only.
	w.Fake.Install(UserAppID, AppUser, "selected", UserSite)

	if got := w.CredsProblems(UserRepo, UserApp); len(got) != 1 || !strings.Contains(got[0], "isn't installed on "+UserRepo) {
		t.Errorf("CredsProblems = %v, want the app not installed", got)
	}

	// Another that selects it too.
	w.Fake.Install(UserAppID, AppUser, "selected", UserRepo)

	if got := w.CredsProblems(UserRepo, UserApp); len(got) != 0 {
		t.Errorf("CredsProblems = %v, want none", got)
	}

	w.Fake.DeleteRepoVariable(UserRepo, VarSlug)
	w.Fake.SetRepoSecret(UserRepo, SecretKey, w.Keys[2].KeyPEM)

	got := strings.Join(w.CredsProblems(UserRepo, UserApp), "\n")
	for _, want := range []string{"sees no " + VarSlug, "but its " + SecretKey + " holds " + Fingerprint(t, w.Keys[2])} {
		if !strings.Contains(got, want) {
			t.Errorf("CredsProblems lacks %q:\n%s", want, got)
		}
	}

	// A key whose fingerprint the variable names, but that isn't the app's.
	w.SetRepoCreds(t, UserRepo, UserAppID, UserAppSlug, UserAppClientID, w.Keys[3])

	if got := w.CredsProblems(UserRepo, UserApp); len(got) != 1 || !strings.Contains(got[0], "isn't one of app 11's") {
		t.Errorf("CredsProblems = %v, want the key refused", got)
	}

	// The organization's, visible to the repository, count.
	w.SetOrgCreds(t)
	w.Fake.Install(OrgAppID, AppOrg, "all")

	if got := w.CredsProblems(OrgRepo, OrgApp); len(got) == 0 {
		t.Error("CredsProblems = none, for credentials visible to no repository")
	}

	for _, name := range append(AppVars(), SecretKey) {
		get := w.Fake.OrgVariable
		set := w.Fake.SetOrgVariable

		if name == SecretKey {
			get, set = w.Fake.OrgSecret, w.Fake.SetOrgSecret
		}

		item, _ := get(AppOrg, name)
		item.Repos = []int64{201}
		set(AppOrg, name, item)
	}

	if got := w.CredsProblems(OrgRepo, OrgApp); len(got) != 0 {
		t.Errorf("CredsProblems = %v, want none", got)
	}

	// A deleted app's credentials are no use.
	w.Fake.DeleteApp(OrgApp.ID)

	if got := strings.Join(w.CredsProblems(OrgRepo, OrgApp), "\n"); !strings.Contains(got, "isn't one of app 22's") {
		t.Errorf("CredsProblems = %v, want the key refused, for a deleted app", got)
	}
}

func TestRecordProblemsSaysWhenTheAppIsntRecorded(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})

	if got := w.RecordProblems(t, UserApp); len(got) != 1 {
		t.Errorf("RecordProblems = %v, want one", got)
	}

	w.WriteRecord(t, AppRecord(AppUser, "user", 9, "other", "Iv23other", "none", ""))

	if got := w.RecordProblems(t, UserApp); len(got) != 1 || !strings.Contains(got[0], "app 9") {
		t.Errorf("RecordProblems = %v, want the other app named", got)
	}

	w.WriteRecord(t, AppRecord(AppUser, "user", UserAppID, UserAppSlug, UserAppClientID, "none", ""))

	if got := w.RecordProblems(t, UserApp); len(got) != 0 {
		t.Errorf("RecordProblems = %v, want none", got)
	}
}

func TestSweepFindsTheCommandTheOutputNames(t *testing.T) {
	t.Parallel()

	same := []string{"install", "--apply"}

	for _, tt := range []struct {
		name string
		res  Result
		want []string
	}{
		{"none", Result{Stderr: "checkmuxer: failed"}, same},
		{
			"on a line of its own",
			Result{Stderr: "Finish the install with:\n  /tmp/x/checkmuxer github app install --import-key-file '/tmp/it'\\''s.pem' --apply\n"},
			[]string{"install", "--import-key-file", "/tmp/it's.pem", "--apply"},
		},
		{
			"in backquotes",
			Result{Stderr: "checkmuxer: run `checkmuxer github app key rotate --apply` next"},
			[]string{"key", "rotate", "--apply"},
		},
		{
			"after a required user action",
			Result{Stdout: "Required user action: once it is deleted there, drop it with:\n  checkmuxer github app key forget --apply\n"},
			same,
		},
		{
			"with a quoted executable",
			Result{Stderr: "run `'/tmp/a b/checkmuxer' github app key rotate --apply` next"},
			[]string{"key", "rotate", "--apply"},
		},
		{
			"with a backquote in a quoted path",
			Result{Stderr: "run `checkmuxer github app key rotate --apply --data-dir '/tmp/a`b'` next"},
			[]string{"key", "rotate", "--apply", "--data-dir", "/tmp/a`b"},
		},
		{
			"with a command in a quoted path",
			Result{Stderr: "run `checkmuxer github app key rotate --data-dir '/tmp/`checkmuxer github app delete --apply`'` next"},
			same,
		},
		{"without --apply", Result{Stderr: "Delete it first with `checkmuxer github app delete --owner acme`"}, same},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := (SweepCase{}).nextArgs(tt.res, same); strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Errorf("nextArgs = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSweepSeesARetryThatRepeatsTheArguments(t *testing.T) {
	t.Parallel()

	res := Result{Stderr: "run `checkmuxer github app install --apply` again"}

	if got, ok := (SweepCase{}).suggestedArgs(res); !ok || strings.Join(got, "|") != "install|--apply" {
		t.Errorf("suggestedArgs = %q, %v, want the command named", got, ok)
	}

	if got, ok := (SweepCase{}).suggestedArgs(Result{Stderr: "checkmuxer: failed"}); ok {
		t.Errorf("suggestedArgs = %q, true, want none", got)
	}
}

func TestSweepReadsEveryPrintedCommand(t *testing.T) {
	t.Parallel()

	res := Result{
		Stdout: "Required user action: drop it with:\n\n  /tmp/x/checkmuxer github app key forget --fingerprint K --apply\n",
		Stderr: "see `checkmuxer github app delete --owner acme` or `checkmuxer github app key list`",
	}

	var got []string
	for _, h := range printedHints(res) {
		got = append(got, strings.Join(h, " "))
	}

	want := "delete --owner acme|key list|key forget --fingerprint K --apply"
	if strings.Join(got, "|") != want {
		t.Errorf("printedHints = %q, want %q", got, want)
	}
}

func TestHintsOnTheServer(t *testing.T) {
	t.Parallel()

	w := &AppWorld{dataDir: "/tmp/a b/data"}
	good := "--hostname " + AppHost + " --data-dir '/tmp/a b/data'"

	for _, tt := range []struct {
		name   string
		stderr string
		want   int // the problems
	}{
		{"none printed", "checkmuxer: failed", 0},
		{"on the server", "run `checkmuxer github app key list " + good + "`", 0},
		{"without the host", "run `checkmuxer github app key list --data-dir '/tmp/a b/data'`", 1},
		{"without the data directory", "run `checkmuxer github app key list --hostname " + AppHost + "`", 1},
		{"on another data directory", "run `checkmuxer github app key list --hostname " + AppHost + " --data-dir /tmp/other`", 1},
		{"a second one wrong", "run `checkmuxer github app key list " + good + "` or `checkmuxer github app delete --owner acme`", 2},
		{"a flag without its value", "run `checkmuxer github app key list --hostname " + AppHost + " --data-dir`", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := hintsOnTheServer(w, Result{Stderr: tt.stderr}); len(got) != tt.want {
				t.Errorf("hintsOnTheServer = %q, want %d problems", got, tt.want)
			}
		})
	}
}

func TestSnapshotTracksFilesByContent(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	before := w.snapshot(t)

	path := w.UserAppFileStore(t)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "x.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	after := w.snapshot(t)

	want := []string{"data/checkmuxer", "data/checkmuxer/keys/" + AppHost}
	if got := after.writtenDirs(before); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("writtenDirs = %v, want %v", got, want)
	}

	if fps := after.keys()[Fingerprint(t, w.Keys[0])]; len(fps) != 1 {
		t.Errorf("keys = %v, want the stored key", after.keys())
	}
}

func TestSnapshotTracksAFileRewrittenTheSame(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	w.UserAppFileStore(t)
	before := w.snapshot(t)

	// Rewritten the same, by a rename over it, as the App record is saved.
	record := w.RecordPath()

	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(record+".tmp", data, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Rename(record+".tmp", record); err != nil {
		t.Fatal(err)
	}

	after := w.snapshot(t)

	if got := after.writtenDirs(before); strings.Join(got, "|") != "data/checkmuxer" {
		t.Errorf("writtenDirs = %v, want data/checkmuxer", got)
	}

	if d := diffLines(before.lines(), after.lines()); d != "" {
		t.Errorf("diffLines = %s, want none, for the same content", d)
	}
}

func TestSnapshotsDifferWhenTheirKeysSwapWhatTheyAre(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	old, cur := Fingerprint(t, w.Keys[0]), Fingerprint(t, w.Keys[2])

	w.WriteRecord(t, AppRecord(AppUser, "user", UserAppID, UserAppSlug, UserAppClientID, "none", "",
		KeyRecord{FP: old, Orphaned: true}, KeyRecord{FP: cur, Stored: true, Holders: []string{UserRepo}}))
	a := w.snapshot(t)

	w.WriteRecord(t, AppRecord(AppUser, "user", UserAppID, UserAppSlug, UserAppClientID, "none", "",
		KeyRecord{FP: old, Stored: true, Holders: []string{UserRepo}}, KeyRecord{FP: cur, Orphaned: true}))
	b := w.snapshot(t)

	if d := diffLines(a.lines(), b.lines()); d == "" {
		t.Error("diffLines = none, for keys that swapped what they are")
	}

	if d := diffLines(a.lines(), a.lines()); d != "" {
		t.Errorf("diffLines = %s, want none", d)
	}
}

func TestSweepChecksCatchAChangeOnThisComputerAfterARateLimit(t *testing.T) {
	t.Parallel()

	w := NewAppWorld(t, WorldOptions{})
	record, err := filepath.Rel(w.dir, w.RecordPath())
	if err != nil {
		t.Fatal(err)
	}

	saved := "home/kept.pem"

	atLimit := map[string]string{record: "0600 apps: []", "given/new.pem": "0600 key SHA256:new"}
	after := map[string]string{record: "0600 apps: [one]", saved: "0600 key SHA256:old"}

	got := keptStillAtRateLimit(w, atLimit, after, Result{Stderr: "kept the key in " + filepath.Join(w.dir, saved)})
	if len(got) != 1 || got[0] != "deleted given/new.pem after the rate limit" {
		t.Errorf("keptStillAtRateLimit = %v, want given/new.pem deleted", got)
	}

	// A key written to a file the output doesn't name is a change too.
	if got := keptStillAtRateLimit(w, atLimit, after, Result{}); len(got) != 2 {
		t.Errorf("keptStillAtRateLimit = %v, want two", got)
	}
}

func TestNamesFixMatchesTheHoldersWholeName(t *testing.T) {
	t.Parallel()

	// With no secret, there is no fingerprint to set: naming the holder is
	// enough.
	for _, tt := range []struct {
		out, holder string
		want        bool
	}{
		{"set acme's fingerprint", AppOrg, true},
		{"set acme/api's fingerprint", AppOrg, false},
		{"set " + OrgRepo + "-extra's fingerprint", OrgRepo, false},
		{"set " + OrgRepo + "'s fingerprint", OrgRepo, true},
		{"- " + OrgRepo + "\n", OrgRepo, true},
	} {
		if got := namesFix(tt.out, tt.holder, githubfake.State{}); got != tt.want {
			t.Errorf("namesFix(%q, %s) = %v, want %v", tt.out, tt.holder, got, tt.want)
		}
	}
}

// reportingJob is a job of one run, which reports a check run lint that
// passes, as a reportingRun in which it does.
func reportingJob() (ReportingCase, reportingRun) {
	c := ReportingCase{
		Name:        "run",
		Steps:       []ReportingStep{{Script: "checkmuxer run --name lint -- echo out"}},
		Output:      []string{"out"},
		Conclusions: map[string]string{"lint": "success"},
	}

	r := reportingRun{
		Stdout:    "out\n",
		exits:     []int{0, 0},
		checkRuns: []githubfake.CheckRun{{Name: "lint", Status: "completed", Conclusion: "success"}},
		summary:   "## Checks\n\n- ✅ [lint](https://github.example/octo/repo/runs/1): success in 1s\n",
	}

	return c, r
}

func TestReportingSweepChecksPassAJobThatKeepsTheRule(t *testing.T) {
	t.Parallel()

	c, r := reportingJob()
	if got := c.check(r); len(got) != 0 {
		t.Errorf("check = %v, want none", got)
	}

	// A check run cancelled, or that finalize couldn't cancel and says so,
	// is what the Cases say a fault may leave.
	r.checkRuns[0].Conclusion = "cancelled"
	if got := c.check(r); len(got) != 0 {
		t.Errorf("check = %v, want none for a cancelled check run", got)
	}

	r.checkRuns[0].Status = "in_progress"
	r.summary = "## Checks\n\n- ⏳ [lint](https://github.example/octo/repo/runs/1): in progress, as it couldn't be cancelled\n"

	if got := c.check(r); len(got) != 0 {
		t.Errorf("check = %v, want none for a check run finalize says it couldn't cancel", got)
	}
}

func TestReportingSweepChecksCatchWhatFailsTheJob(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		change func(r *reportingRun)
		want   string
	}{
		"a step's exit code": {func(r *reportingRun) { r.exits[0] = 1 }, "B16 exit: step 1"},
		"lost output":        {func(r *reportingRun) { r.Stdout = "" }, `B16 output: "out" reaches the job log 0 times`},
		"output twice":       {func(r *reportingRun) { r.Stdout = strings.Repeat("out\n", 2) }, `B16 output: "out" reaches the job log 2 times`},
		"a wrong conclusion": {func(r *reportingRun) { r.checkRuns[0].Conclusion = "failure" }, "B16 state: check run lint concludes failure"},
		"a check run left open": {
			func(r *reportingRun) { r.checkRuns[0].Status = "in_progress" },
			"B16 state: check run lint is left in_progress",
		},
		"a check run made twice": {
			func(r *reportingRun) { r.checkRuns = append(r.checkRuns, r.checkRuns[0]) },
			"B16 state: made 2 check runs lint",
		},
		"no step summary": {func(r *reportingRun) { r.summary = "" }, "B16 state: the step summary is"},
		"a check run the summary leaves out": {
			func(r *reportingRun) { r.summary = "## Checks\n\n" },
			"B16 state: the step summary lists check run lint 0 times",
		},
		"a check never created that the summary leaves out": {
			func(r *reportingRun) {
				r.journal = []state.Record{{Event: state.EventStart, Name: "test"}}
			},
			"B16 state: the step summary lists check run test 0 times",
		},
		"no step summary for a check never created": {
			func(r *reportingRun) {
				r.checkRuns, r.summary = nil, ""
				r.journal = []state.Record{{Event: state.EventStart, Name: "lint"}}
			},
			"B16 state: the step summary is",
		},
		"an unreadable journal line": {
			func(r *reportingRun) { r.errs = []error{os.ErrInvalid} },
			"B16 state: the journal has a line it can't read",
		},
		"a collector left running": {
			func(r *reportingRun) {
				r.journal = []state.Record{{Event: state.EventCollector, PID: os.Getpid()}}
			},
			"B16 state: the collector",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, r := reportingJob()
			tc.change(&r)

			got := c.check(r)
			if !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, tc.want) }) {
				t.Errorf("check = %v, want %q", got, tc.want)
			}
		})
	}
}

func TestReportingSweepTakesAnUnreapedCollectorForStopped(t *testing.T) {
	t.Parallel()

	// A child that exits and isn't waited for stays a zombie, as a
	// collector does until init reaps it.
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})

	pid := cmd.Process.Pid

	deadline := time.Now().Add(5 * time.Second)
	for !zombie(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d never became a zombie", pid)
		}

		time.Sleep(pollInterval)
	}

	if stillRuns(pid) {
		t.Errorf("stillRuns(%d) = true for a zombie, want false", pid)
	}
}

func TestReportingSweepChecksCountOnlyWholeLinesOfOutput(t *testing.T) {
	t.Parallel()

	for name, out := range map[string]string{
		"run together with another": "junk out\n",
		"split":                     "ou\nt\n",
		"run on into the next line": "out",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			c, r := reportingJob()
			r.Stdout = out

			got := c.check(r)
			if !slices.ContainsFunc(got, func(p string) bool { return strings.HasPrefix(p, `B16 output: "out" reaches the job log 0 times`) }) {
				t.Errorf("check = %v, want the output lost", got)
			}
		})
	}
}

func TestReportingSweepJobScriptWritesExitCodesUnderAPathWithASpace(t *testing.T) {
	t.Parallel()

	exits := filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(exits, 0o700); err != nil {
		t.Fatal(err)
	}

	script := jobScript([]ReportingStep{{Script: "true"}, {Script: "false"}}, 0)

	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), exitsVar+"="+exits)

	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sh: %v\n%s", err, out)
	}

	for step, want := range map[string]string{"1": "0\n", "2": "1\n"} {
		if got, err := os.ReadFile(filepath.Join(exits, step)); err != nil || string(got) != want {
			t.Errorf("step %s's exit code = %q, %v, want %q", step, got, err, want)
		}
	}
}

func TestKnownRunsUnmadeOnEitherHost(t *testing.T) {
	t.Parallel()

	known := map[string]string{"c | 500 at PUT /x | B5": "bug"}
	k := &knownRuns{known: known, made: map[string]bool{}, swept: map[string]bool{}}

	k.makes("c", []string{"c | base", "c | 500 at PUT /x"})
	k.makes("c"+onSecondHost, []string{"c" + onSecondHost + " | base"})

	got := k.unmade()
	if len(got) != 1 || !strings.Contains(got[0], onSecondHost) {
		t.Errorf("unmade = %q, want the second host's run alone", got)
	}

	k.makes("c"+onSecondHost, []string{"c" + onSecondHost + " | 500 at PUT /x"})

	if got := k.unmade(); len(got) != 0 {
		t.Errorf("unmade = %q, want none", got)
	}
}

func TestKnownRunsExpectFaultsOnTheSecondHostAlone(t *testing.T) {
	t.Parallel()

	known := map[string]string{"c | 500 at PUT /x | B5": "bug", "c | base | B4": "bug"}
	k := &knownRuns{known: known, faultsOnSecondHost: true, made: map[string]bool{}, swept: map[string]bool{}}

	k.makes("c", []string{"c | base"})
	k.makes("c"+onSecondHost, []string{"c" + onSecondHost + " | base", "c" + onSecondHost + " | 500 at PUT /x"})

	if got := k.unmade(); len(got) != 0 {
		t.Errorf("unmade = %q, want none", got)
	}

	// A case whose faults another's stand for makes none of its own.
	k.known = map[string]string{"d | 500 at PUT /x | B5": "bug"}
	k.makes("d"+onSecondHost, []string{"d" + onSecondHost + " | base"})

	if got := k.unmade(); len(got) != 1 || !strings.Contains(got[0], "d"+onSecondHost) {
		t.Errorf("unmade = %q, want d's fault", got)
	}
}

func TestSweptForMergesCasesThatMakeAndCheckTheSame(t *testing.T) {
	t.Parallel()

	run := func(c SweepCase, faults ...string) *faultFree {
		r := &faultFree{c: c}
		for _, name := range faults {
			r.faults = append(r.faults, fault{name: name})
		}

		return r
	}

	first := SweepCase{Name: "install, clean", Command: "install"}
	other := func(change func(c *SweepCase)) SweepCase {
		c := first
		c.Name = "install, other"
		change(&c)

		return c
	}
	same := other(func(*SweepCase) {})

	runs := []*faultFree{
		run(first, "a", "b"),
		nil,
		run(same, "a", "b"),
		run(same, "b", "a"),
		run(same, "a"),
		run(other(func(c *SweepCase) { c.Command = "uninstall" }), "a", "b"),
		run(other(func(c *SweepCase) { c.Unseen = Unseen{Repo: UserRepo} }), "a", "b"),
		run(other(func(c *SweepCase) { c.Selected = 203 }), "a", "b"),
		run(other(func(c *SweepCase) { c.Exit = 1 }), "a", "b"),
	}
	want := []int{0, 1, 0, 3, 4, 5, 6, 7, 8}

	for i, got := range sweptFor(runs) {
		if got != runs[want[i]] {
			t.Errorf("sweptFor[%d] isn't run %d", i, want[i])
		}
	}
}
