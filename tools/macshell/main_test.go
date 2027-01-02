//go:build unix

package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/state"
)

// TestMain runs the command itself when the fake ssh calls it by the name it
// has on the Mac.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "macshell" {
		main()
	}

	pollInterval, heartbeat, watchEvery = 50*time.Millisecond, 100*time.Millisecond, 50*time.Millisecond

	os.Exit(m.Run())
}

const (
	// The command is the last argument; it runs here, as it would on the Mac.
	fakeSSH = `#!/bin/sh
for command; do :; done
sh -c "$command"
exit $?
`
	// Runs is what gh run list reports; each dispatch moves on to the next
	// file of dispatched-N.
	fakeGH = `#!/bin/sh
echo "$*" >> "$FAKE/gh.log"
[ ! -e "$FAKE/offline" ] || exit 1
[ ! -e "$FAKE/fail-once" ] || { rm "$FAKE/fail-once"; exit 1; }
case "$1 $2" in
'run list') cat "$FAKE/runs" 2>/dev/null || echo '[]' ;;
'workflow run')
	n=$(grep -c '^workflow run' "$FAKE/gh.log")
	cp "$FAKE/dispatched-$n" "$FAKE/runs" ;;
'api repos/'*/annotations) echo 'The job was not acquired by Runner of type hosted' ;;
'api repos/'*) if [ -e "$FAKE/session.json" ]; then echo 1; else echo 0; fi ;;
'run download')
	mkdir -p "$7" && cp "$FAKE/session.json" "$7/" ;;
'run view')
	if [ -e "$FAKE/view-$3" ]; then cat "$FAKE/view-$3"; echo '[]' > "$FAKE/runs"; else cat "$FAKE/view"; fi ;;
'run cancel')
	echo '[]' > "$FAKE/runs"
	[ ! -e "$FAKE/ended" ] || exit 1 ;;
*) exit 1 ;;
esac
`
	fakeSudo = `#!/bin/sh
# Removes what its user can't, as sudo does.
shift
for last; do :; done
chmod -R u+w "$last"
exec "$@"
`
	fakeUpterm = `#!/bin/sh
echo "$*" >> "$FAKE/upterm.log"
case "$1 $2" in
'host --detach') echo '{"sshCommand":"ssh id@uptermd.upterm.dev"}' ;;
'session wait') while [ ! -e "$FAKE/stopped" ]; do sleep 0.05; done ;;
'session stop') touch "$FAKE/stopped" ;;
esac
`
	running     = `[{"databaseId":7,"status":"in_progress","displayTitle":"macOS shell (x86_64)"}]`
	sessionJSON = `{"sshCommand":"ssh abc123@uptermd.upterm.dev"}`
)

// output is a buffer that a test reads while a command writes it.
type output struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.buf.String()
}

type env struct {
	t              *testing.T
	fake, repo     string
	home           string
	stdout, stderr output
}

// newEnv is a repository with one commit, a running session, and fakes of gh,
// ssh, mise and upterm.
func newEnv(t *testing.T) *env {
	t.Helper()

	e := &env{t: t, fake: t.TempDir(), repo: t.TempDir(), home: t.TempDir()}
	bin := t.TempDir()

	t.Setenv("HOME", e.home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(e.home, "cache"))
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("FAKE", e.fake)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for name, script := range map[string]string{"ssh": fakeSSH, "gh": fakeGH, "upterm": fakeUpterm, "sudo": fakeSudo, "mise": "#!/bin/sh\n"} {
		write(t, filepath.Join(bin, name), script, 0o700)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	mkdir(t, filepath.Join(e.home, "macshell", "bin"))

	if err := os.Symlink(self, filepath.Join(e.home, "macshell", "bin", "macshell")); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(e.fake, "runs"), running, 0o600)
	write(t, filepath.Join(e.fake, "session.json"), sessionJSON, 0o600)

	t.Chdir(e.repo)
	e.git("init", "--quiet")
	write(t, filepath.Join(e.repo, ".gitignore"), "ignored\n", 0o600)
	write(t, filepath.Join(e.repo, "committed"), "one\n", 0o600)
	e.git("add", "--all")
	e.git("-c", "user.name=t", "-c", "user.email=t@localhost", "commit", "--quiet", "-m", "one")

	return e
}

func (e *env) git(args ...string) string {
	e.t.Helper()

	out, err := git(e.t.Context(), e.repo, nil, args...)
	if err != nil {
		e.t.Fatal(err)
	}

	return out
}

func (e *env) run(ctx context.Context, args ...string) int {
	e.t.Helper()

	return run(ctx, args, strings.NewReader(""), &e.stdout, &e.stderr)
}

func write(t *testing.T, file, content string, mode os.FileMode) {
	t.Helper()

	f, err := os.OpenFile(file, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := io.WriteString(f, content); err != nil {
		t.Fatal(err)
	}

	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); !done(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}

		if err := sleep(t.Context(), 20*time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
}

// pids waits for a command to write n process IDs to file.
func pids(t *testing.T, file string, n int) []int {
	t.Helper()

	var found []int

	eventually(t, "the processes", func() bool {
		data, err := os.ReadFile(file)
		if err != nil || strings.Count(string(data), "\n") < n {
			return false
		}

		found = nil

		for field := range strings.FieldsSeq(string(data)) {
			pid, err := strconv.Atoi(field)
			if err != nil {
				t.Fatal(err)
			}

			found = append(found, pid)
		}

		return true
	})

	return found
}

func gone(t *testing.T, found []int) {
	t.Helper()

	eventually(t, "the processes to end", func() bool {
		return !slices.ContainsFunc(found, state.ProcessRuns)
	})
}

// spawns writes the IDs of a child, of one in a process group of its own, and
// of an orphan without the environment to the file $0.
const spawns = `sleep 300 & echo $! >>"$0"; set -m; sleep 300 & echo $! >>"$0"; set +m; (env -i sleep 300 & echo $! >>"$0"); `

func TestRunCopiesTheWorkingTree(t *testing.T) {
	e := newEnv(t)
	write(t, "committed", "two\n", 0o600)
	write(t, "new", "new\n", 0o600)
	write(t, "ignored", "secret\n", 0o600)
	index := e.git("write-tree")

	script := `cat committed new; ls ignored 2>/dev/null; echo "$GITHUB_WORKSPACE"; echo edited >committed; exit 7`
	if status := e.run(t.Context(), "run", "--", "sh", "-c", script); status != 7 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	w, err := currentWorktree(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	tree := filepath.Join(e.home, "macshell", "trees", w.name)
	if got, want := e.stdout.String(), "two\nnew\n"+tree+"\n"; got != want {
		t.Errorf("output %q, want %q", got, want)
	}

	if e.git("write-tree") != index {
		t.Error("the index changed")
	}

	// Only what changed is sent, deletions too, over what was edited there, and
	// what git ignores there stays.
	write(t, filepath.Join(tree, "ignored"), "a cache\n", 0o600)

	if err := os.Remove("new"); err != nil {
		t.Fatal(err)
	}

	e.stdout = output{}

	if status := e.run(t.Context(), "run", "--", "sh", "-c", "cat committed ignored; ls new"); status == 0 {
		t.Error("new is still there")
	}

	if got := e.stdout.String(); got != "two\na cache\n" {
		t.Errorf("output %q", got)
	}
}

func TestRunSendsEverythingAgainAfterALostCopy(t *testing.T) {
	e := newEnv(t)
	if status := e.run(t.Context(), "run", "--", "true"); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	if err := os.RemoveAll(filepath.Join(e.home, "macshell", "trees")); err != nil {
		t.Fatal(err)
	}

	write(t, "committed", "two\n", 0o600)

	if status := e.run(t.Context(), "run", "--", "cat", "committed"); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	if got := e.stdout.String(); got != "two\n" || !strings.Contains(e.stderr.String(), "sending everything") {
		t.Errorf("output %q: %s", got, &e.stderr)
	}
}

func TestRunReplacesACopyThatCannotBeUpdated(t *testing.T) {
	e := newEnv(t)
	if status := e.run(t.Context(), "run", "--", "true"); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	w, err := currentWorktree(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	// As a git that was killed leaves it.
	tree := filepath.Join(e.home, "macshell", "trees", w.name)
	write(t, filepath.Join(tree, ".git", "index.lock"), "", 0o600)
	// As a command run with sudo may leave it, for git and the user alike.
	locked := filepath.Join(tree, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(locked, "file"), "", 0o600)

	if err := os.Chmod(locked, 0o500); err != nil { //nolint:gosec // A directory nothing can be removed from.
		t.Fatal(err)
	}

	write(t, "committed", "two\n", 0o600)

	if status := e.run(t.Context(), "run", "--", "cat", "committed"); status != 0 || e.stdout.String() != "two\n" {
		t.Errorf("status %d, output %q: %s", status, e.stdout.String(), &e.stderr)
	}
}

func TestCommandLeavesNothingRunning(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.fake, "pids")

	if status := e.run(t.Context(), "run", "--", "bash", "-c", spawns+"exit 0", file); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	gone(t, pids(t, file, 3))
}

func TestInterruptKillsTheCommand(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.fake, "pids")
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "run", "--", "bash", "-c", spawns+"wait", file) }()

	found := pids(t, file, 3)

	cancel()

	if got := <-status; got != 130 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}

	gone(t, found)
}

func TestSilentClientKillsTheCommand(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.fake, "pids")
	repo, err := currentWorktree(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	_, bundle, err := repo.bundle(t.Context(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}

	stdin, client := io.Pipe()
	defer closePipe(t, client)

	header := `{"tree":"t","silence":2000000000,"bundleSize":` + strconv.Itoa(len(data)) +
		`,"args":["bash","-c",` + strconv.Quote(spawns+"wait") + `,` + strconv.Quote(file) + `]}` + "\n"
	status := make(chan int)

	go func() { status <- run(t.Context(), []string{"supervise"}, stdin, &e.stdout, &e.stderr) }()

	if _, err := client.Write(append([]byte(header), data...)); err != nil {
		t.Fatal(err)
	}

	// Beats until the command runs, then stays open and says nothing more, as a
	// frozen client's would.
	eventually(t, "the processes", func() bool {
		if _, err := io.WriteString(client, "\n"); err != nil {
			t.Fatal(err)
		}

		written, err := os.ReadFile(file)

		return err == nil && strings.Count(string(written), "\n") == 3
	})
	found := pids(t, file, 3)

	if got := <-status; got != 130 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}

	gone(t, found)
}

func TestSilenceWhileTheCodeArrivesEndsSupervise(t *testing.T) {
	e := newEnv(t)
	stdin, client := io.Pipe()
	defer closePipe(t, client)

	status := make(chan int)

	go func() { status <- run(t.Context(), []string{"supervise"}, stdin, &e.stdout, &e.stderr) }()

	if _, err := io.WriteString(client, `{"tree":"t","silence":100000000,"bundleSize":100}`+"\n"); err != nil {
		t.Fatal(err)
	}

	if got := <-status; got != 130 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}
}

func TestWatchRunsAgainOnAChange(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "watch", "--", "cat", "committed") }()

	eventually(t, "the first run", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })
	write(t, "committed", "two\n", 0o600)
	eventually(t, "the second run", func() bool { return e.stdout.String() == "one\ntwo\n" })

	// It carries on when GitHub stops answering, and runs the change once it does.
	offline := filepath.Join(e.fake, "offline")
	write(t, offline, "", 0o600)
	write(t, "committed", "three\n", 0o600)
	eventually(t, "the failure", func() bool { return strings.Contains(e.stderr.String(), "trying again") })

	if err := os.Remove(offline); err != nil {
		t.Fatal(err)
	}

	eventually(t, "the third run", func() bool { return e.stdout.String() == "one\ntwo\nthree\n" })
	cancel()

	if got := <-status; got != 130 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}
}

func TestWatchTriesAgainWhatMayNotHaveArrived(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "watch", "--", "bash", "-c", "echo ran; exit 255") }()

	eventually(t, "the last try", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })
	cancel()

	if got := <-status; got != 130 || e.stdout.String() != strings.Repeat("ran\n", deliveries) {
		t.Errorf("status %d, output %q: %s", got, e.stdout.String(), &e.stderr)
	}
}

func TestWatchLeavesAStoppedSessionStopped(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)
	runs := filepath.Join(e.fake, "runs")

	// The session ends under the run of the second change, as stop ends it.
	script := `! grep -q two committed || { echo "[]" >"$1"; exit 255; }`

	go func() { status <- e.run(ctx, "watch", "--", "sh", "-c", script, "sh", runs) }()

	eventually(t, "the first run", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })
	write(t, "committed", "two\n", 0o600)
	eventually(t, "watch to wait", func() bool { return strings.Contains(e.stderr.String(), "without a session; waiting") })
	cancel()
	<-status

	log, err := os.ReadFile(filepath.Join(e.fake, "gh.log"))
	if err != nil || strings.Contains(string(log), "workflow run ") {
		t.Errorf("gh got %q, %v", log, err)
	}
}

func TestWatchDoesNotRerunAfterAFailedSnapshot(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "watch", "--", "cat", "committed") }()

	eventually(t, "the first run", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })

	// git can't read it, so the snapshot fails.
	write(t, "unreadable", "x", 0o000)
	eventually(t, "the failure", func() bool { return strings.Contains(e.stderr.String(), "trying again") })

	if err := os.Remove("unreadable"); err != nil {
		t.Fatal(err)
	}

	// Long enough for the next try to have run the command, were it to.
	if err := sleep(t.Context(), 3*retryAfter*watchEvery); err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(e.stderr.String(), "waiting for a change"); got != 1 {
		t.Errorf("%d runs: %s", got, &e.stderr)
	}

	cancel()
	<-status
}

func TestWatchRunsAChangeAfterGitHubFailedOnce(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.fake, "dispatched-1"), running, 0o600)

	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "watch", "--", "cat", "committed") }()

	eventually(t, "the first run", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })

	// The session idled out, and GitHub fails as the next one is looked for.
	write(t, filepath.Join(e.fake, "runs"), "[]", 0o600)
	write(t, filepath.Join(e.fake, "fail-once"), "", 0o600)
	write(t, "committed", "two\n", 0o600)
	eventually(t, "the second run", func() bool { return strings.Contains(e.stdout.String(), "two\n") })
	cancel()
	<-status
}

func TestWatchRunsAgainWhatTheMacKilledForSilence(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)
	script := `echo ran; echo "$1" >&2; exit 130`

	go func() { status <- e.run(ctx, "watch", "--", "sh", "-c", script, "sh", silenced) }()

	eventually(t, "the last try", func() bool { return strings.Contains(e.stderr.String(), "waiting for a change") })
	cancel()
	<-status

	if e.stdout.String() != strings.Repeat("ran\n", deliveries) {
		t.Errorf("output %q: %s", e.stdout.String(), &e.stderr)
	}
}

func TestWatchOutlivesANetworkThatGoesDuringItsFirstRun(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)
	offline := filepath.Join(e.fake, "offline")

	go func() { status <- e.run(ctx, "watch", "--", "sh", "-c", `touch "$1"; exit 255`, "sh", offline) }()

	tries := func(n int) func() bool {
		return func() bool { return strings.Count(e.stderr.String(), "trying again") >= n }
	}

	eventually(t, "two more tries", tries(3))
	// A change made meanwhile doesn't make it a watch that never got going.
	write(t, "committed", "two\n", 0o600)
	eventually(t, "the tries after a change", tries(5))
	cancel()

	if got := <-status; got != 130 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}
}

func TestShellThatLosesItsConnectionLeavesNothing(t *testing.T) {
	e := newEnv(t)
	file := filepath.Join(e.fake, "pids")
	// The shell gets the hangup that the session sends, with a job that
	// wouldn't heed it.
	script := "trap '' HUP\nsleep 60 &\necho $! >" + file + "\nkill -HUP $PPID\nwait\n"
	status := make(chan int)

	go func() { status <- run(t.Context(), []string{"shell"}, strings.NewReader(script), &e.stdout, &e.stderr) }()

	found := pids(t, file, 1)

	select {
	case <-status:
	case <-time.After(20 * time.Second):
		t.Fatalf("the shell is still open: %s", &e.stderr)
	}

	gone(t, found)
}

func TestWatchGivesUpOnRunnersUntilTheNextChange(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(t.Context())
	status := make(chan int)

	go func() { status <- e.run(ctx, "watch", "--", "true") }()

	waits := func(n int) func() bool {
		return func() bool { return strings.Count(e.stderr.String(), "waiting for a change") >= n }
	}

	eventually(t, "the first run", waits(1))

	// The session idled out, and no runner takes another's job.
	if err := os.Remove(filepath.Join(e.fake, "session.json")); err != nil {
		t.Fatal(err)
	}

	for n := 1; n <= maxDispatches; n++ {
		id := strconv.Itoa(100 + n)
		write(t, filepath.Join(e.fake, "dispatched-"+strconv.Itoa(n)),
			`[{"databaseId":`+id+`,"status":"queued","displayTitle":"(x86_64)"}]`, 0o600)
		// Gone from the list once it is looked at.
		write(t, filepath.Join(e.fake, "view-"+id),
			`{"status":"completed","conclusion":"failure","jobs":[{"databaseId":5,"steps":[]}]}`, 0o600)
	}

	write(t, filepath.Join(e.fake, "runs"), "[]", 0o600)
	write(t, "committed", "two\n", 0o600)
	eventually(t, "watch to give up", waits(2))
	cancel()
	<-status

	if !strings.Contains(e.stderr.String(), "no runner took the job in 8 runs") {
		t.Errorf("said %s", &e.stderr)
	}
}

func TestShellOpensInTheCopy(t *testing.T) {
	e := newEnv(t)

	status := run(t.Context(), []string{"shell"}, strings.NewReader("cat committed; exit 3\n"), &e.stdout, &e.stderr)
	if status != 3 || !strings.Contains(e.stdout.String(), "one\n") {
		t.Errorf("status %d, output %q: %s", status, e.stdout.String(), &e.stderr)
	}
}

func TestStartReplacesARunNoRunnerTook(t *testing.T) {
	e := newEnv(t)
	session := filepath.Join(e.fake, "session.json")

	if err := os.Remove(session); err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(e.fake, "runs"), "[]", 0o600)
	write(t, filepath.Join(e.fake, "dispatched-1"), `[{"databaseId":1,"status":"queued","displayTitle":"(x86_64)"}]`, 0o600)
	write(t, filepath.Join(e.fake, "dispatched-2"), `[{"databaseId":2,"status":"queued","displayTitle":"(x86_64)"}]`, 0o600)
	// Only the first run was dropped, so the second is waited for.
	write(t, filepath.Join(e.fake, "view-1"), `{"status":"completed","conclusion":"failure","jobs":[{"databaseId":5,"steps":[]}]}`, 0o600)
	write(t, filepath.Join(e.fake, "view"), `{"status":"queued"}`, 0o600)

	status := make(chan int)

	go func() { status <- e.run(t.Context(), "start") }()

	eventually(t, "the second run", func() bool {
		runs, err := os.ReadFile(filepath.Join(e.fake, "runs"))

		return err == nil && strings.Contains(string(runs), `"databaseId":2`)
	})
	write(t, session, sessionJSON, 0o600)

	if got := <-status; got != 0 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}
}

func TestStartPicksTheArchitecture(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.fake, "dispatched-1"),
		`[{"databaseId":8,"status":"queued","displayTitle":"macOS shell (arm64)"}]`, 0o600)

	// The running Intel session does for any and for x86_64, not for arm64.
	for _, args := range [][]string{{"start"}, {"start", "-arch="}, {"start", "-arch=x86_64"}, {"start", "-arch=arm64"}} {
		if status := e.run(t.Context(), args...); status != 0 {
			t.Fatalf("%q: status %d: %s", args, status, &e.stderr)
		}
	}

	log, err := os.ReadFile(filepath.Join(e.fake, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(string(log), "workflow run "); got != 1 || !strings.Contains(string(log), "--ref main -f arch=arm64\n") {
		t.Errorf("gh got %q", log)
	}

	if status := e.run(t.Context(), "start", "-arch=amd64"); status != 1 {
		t.Errorf("status %d: %s", status, &e.stderr)
	}
}

func TestStartDoesNotWaitForAQueuedArm64Run(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.fake, "runs"), `[{"databaseId":9,"status":"queued","displayTitle":"(arm64)"}]`, 0o600)
	write(t, filepath.Join(e.fake, "dispatched-1"), running, 0o600)

	if status := e.run(t.Context(), "start"); status != 0 || !strings.Contains(e.stderr.String(), "waiting for an x86_64") {
		t.Errorf("status %d: %s", status, &e.stderr)
	}
}

func TestStartFailsWithTheRun(t *testing.T) {
	for name, test := range map[string]struct{ view, session, want string }{
		"cancelled run": {view: `{"status":"completed","conclusion":"cancelled","url":"URL"}`, want: "(cancelled): URL"},
		"never started": {view: `{"status":"completed","conclusion":"startup_failure","url":"URL"}`, want: "(startup_failure): URL"},
		"failed run":    {view: `{"status":"completed","conclusion":"failure","url":"URL","jobs":[{"steps":[{}]}]}`, want: "(failure): URL"},
		"bad destination": {
			session: `{"sshCommand":"ssh -oProxyCommand=x@uptermd.upterm.dev"}`, want: "unexpected ssh command",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			write(t, filepath.Join(e.fake, "view"), test.view, 0o600)

			if test.session == "" {
				if err := os.Remove(filepath.Join(e.fake, "session.json")); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, filepath.Join(e.fake, "session.json"), test.session, 0o600)
			}

			if status := e.run(t.Context(), "start"); status != 1 || !strings.Contains(e.stderr.String(), test.want) {
				t.Errorf("status %d: %s", status, &e.stderr)
			}
		})
	}
}

func TestStopIsContentWithARunThatEndedByItself(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.fake, "ended"), "", 0o600)

	if status := e.run(t.Context(), "stop"); status != 0 {
		t.Errorf("status %d: %s", status, &e.stderr)
	}
}

func TestStopCancelsTheRuns(t *testing.T) {
	e := newEnv(t)

	if status := e.run(t.Context(), "stop"); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	log, err := os.ReadFile(filepath.Join(e.fake, "gh.log"))
	if err != nil || !strings.Contains(string(log), "run cancel 7\n") {
		t.Errorf("gh got %q, %v", log, err)
	}
}

func TestHostAndWaitEndAnIdleSession(t *testing.T) {
	e := newEnv(t)
	t.Setenv("RUNNER_TEMP", e.fake)

	if status := e.run(t.Context(), "host"); status != 0 {
		t.Fatalf("status %d: %s", status, &e.stderr)
	}

	log, err := os.ReadFile(filepath.Join(e.fake, "upterm.log"))
	if err != nil || !strings.Contains(string(log), "--authorized-user github:aucampia ") {
		t.Errorf("upterm got %q, %v", log, err)
	}

	limit, check := idleLimit, idleCheck
	idleLimit, idleCheck = 300*time.Millisecond, 50*time.Millisecond

	defer func() { idleLimit, idleCheck = limit, check }()

	// A process that is using the session keeps it.
	dirs, err := newRemoteDirs("t")
	if err != nil {
		t.Fatal(err)
	}

	unregister, err := dirs.register()
	if err != nil {
		t.Fatal(err)
	}

	status := make(chan int)

	go func() { status <- e.run(t.Context(), "wait") }()

	select {
	case got := <-status:
		t.Fatalf("ended with %d while in use: %s", got, &e.stderr)
	case <-time.After(time.Second):
	}

	unregister()

	if got := <-status; got != 0 {
		t.Errorf("status %d: %s", got, &e.stderr)
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"run"}, {"run", "--"}, {"shell", "x"}, {"terminal"}, {"nothing"}} {
		var stderr output
		if status := run(t.Context(), args, nil, io.Discard, &stderr); status != 1 || !strings.Contains(stderr.String(), "usage:") {
			t.Errorf("%q: status %d: %s", args, status, &stderr)
		}
	}
}

func closePipe(t *testing.T, pipe io.Closer) {
	t.Helper()

	if err := pipe.Close(); err != nil {
		t.Error(err)
	}
}
