package cli_test

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/state"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// shell runs script in an Actions environment of its own, and returns its
// result and the fake it reported to.
func shell(t *testing.T, script string) (spec.Result, *githubfake.Server) {
	t.Helper()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	res := spec.Shell(t, spec.Options{Env: env}, script)
	waitForCollectors(t, env)

	return res, fake
}

// closePipe reads a pipe by closing it, then says so, which untilClosed
// waits for, so what follows it writes into a closed pipe.
const (
	closePipe   = `{ exec <&-; : >"$HOME/closed"; }`
	untilClosed = `until [ -e "$HOME/closed" ]; do sleep 0.02; done`
)

const jobDir = `job=$(echo "$CHECKMUXER_STATE_DIR"/*); `

func TestBeginEvalWithoutFIFOFails(t *testing.T) {
	t.Parallel()

	res, fake := shell(t, `checkmuxer begin --eval x`)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--eval needs --fifo")

	if runs := fake.CheckRuns(); len(runs) != 0 {
		t.Errorf("check runs = %+v", runs)
	}
}

func TestEndWarnsOfEachJournalLineItCantRead(t *testing.T) {
	t.Parallel()

	res, _ := shell(t, `checkmuxer begin d; `+jobDir+`printf 'one\ntwo\n' >>"$job/journal.jsonl"; checkmuxer end d 0`)

	wantExit(t, res, 0)

	if n := strings.Count(res.Stderr, "journal.jsonl line "); n != 2 {
		t.Errorf("stderr = %q, want end to warn of both lines", res.Stderr)
	}
}

func TestBeginSendsOutputLiveByDefault(t *testing.T) {
	t.Parallel()

	// The loop ends only if the output arrives before end: at-end, it would
	// wait until the shell is killed.
	res, _ := shell(t, `
		checkmuxer begin --fifo d >"$HOME/log"
		echo built >"$(checkmuxer fifo d stdout)"
		until grep -q built "$HOME/log"; do sleep 0.05; done
		checkmuxer end d 0
	`)

	wantExit(t, res, 0)
}

func TestBeginThatCantMakeItsFIFOsStillReports(t *testing.T) {
	t.Parallel()

	res, fake := shell(t, `
		checkmuxer begin first
		`+jobDir+`rm -r "$job/sessions"; touch "$job/sessions"
		checkmuxer begin --fifo d
		checkmuxer fifo d stdout
	`)

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "/dev/stdout\n")
	wantContains(t, "stderr", res.Stderr, "d: mkdir ", "could not start collecting output, so it only goes to the job log: mkfifo",
		"d: the check is open, but its collector couldn't start, so this stdout only goes to the job log")

	if runs := fake.CheckRuns(); len(runs) != 2 {
		t.Errorf("check runs = %+v, want d reported too", runs)
	}
}

func TestTeeOutsideActionsWarnsWhenItsStdoutIsAClosedPipe(t *testing.T) {
	t.Parallel()

	res := spec.Run(t, spec.Options{Env: spec.LocalEnv(t)}, "bash", "-c",
		`{ `+untilClosed+`; echo lost; } | checkmuxer tee d | `+closePipe+`; exit "${PIPESTATUS[1]}"`)

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "d: some of the output didn't reach the job log")
}

func TestEndThatCantRecordLeavingPrintsTheOutputOnlyForTheLastMember(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)

	for name, tt := range map[string]struct {
		begins  string
		printed bool
	}{
		"the last member": {"checkmuxer begin --fifo --job-log at-end d", true},
		"one of two":      {"checkmuxer begin --fifo --job-log at-end d; checkmuxer begin d", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, fake := shell(t, tt.begins+`
				echo built >"$(checkmuxer fifo d stdout)"
				`+jobDir+`chmod 400 "$job/journal.jsonl"
				checkmuxer end d 0
				rc=$?
				chmod 600 "$job/journal.jsonl"
				exit $rc
			`)

			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "d: not reported")

			if got := strings.Contains(res.Stdout, "built\n"); got != tt.printed {
				t.Errorf("stdout = %q, output printed %v, want %v", res.Stdout, got, tt.printed)
			}

			if run := onlyCheckRun(t, fake); run.Status == "completed" {
				t.Errorf("check run = %+v, want left open", run)
			}
		})
	}
}

func TestEndCompletesACheckWhoseOutputItCantRead(t *testing.T) {
	t.Parallel()

	for name, spoil := range map[string]string{
		"no permission": `chmod 000 "$log"`,
		"a directory":   `rm "$log"; mkdir "$log"; touch "$log/x"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if name == "no permission" {
				skipAsRoot(t)
			}

			res, fake := shell(t, `
				checkmuxer begin --fifo --job-log at-end d
				echo built >"$(checkmuxer fifo d stdout)"
				`+jobDir+`log=$(echo "$job"/sessions/*/log); `+spoil+`
				checkmuxer end d 0
			`)

			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "could not print the output", "could not read the output")

			if run := onlyCheckRun(t, fake); run.Conclusion != "success" || run.Output.Text != "" {
				t.Errorf("check run = %+v, want success with no output", run)
			}
		})
	}
}

func TestEndSaysNothingOfAnOutputThatWasNeverKept(t *testing.T) {
	t.Parallel()

	res, fake := shell(t, `
		checkmuxer begin --fifo --job-log at-end d
		`+jobDir+`rm "$job"/sessions/*/log && checkmuxer end d 0
	`)

	wantExit(t, res, 0)
	wantLacks(t, "stderr", res.Stderr, "could not print")

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" {
		t.Errorf("check run = %+v", run)
	}
}

func TestEndOfACheckNeverCreatedSaysSo(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})
	res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, `checkmuxer begin d; checkmuxer end d 0`)

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "could not create the check run", "the check run was never created, so it isn't completed")
}

func TestFifoSaysWhyAnOpenCheckTakesNoOutput(t *testing.T) {
	t.Parallel()

	res, _ := shell(t, `
		checkmuxer begin plain
		checkmuxer fifo plain stderr
		checkmuxer fifo absent stdout
	`)

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "/dev/stderr\n/dev/stdout\n")
	wantContains(t, "stderr", res.Stderr,
		"plain: the check is open, but its first begin had no --fifo, so this stderr only goes to the job log",
		"absent: no open check run from begin --fifo, so this stdout only goes to the job log")
}

func TestFifoDoesNotCallACheckOpenThatHasNoOpenCheckRun(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		refused bool
		script  string
	}{
		"never created": {refused: true, script: `checkmuxer begin d; checkmuxer fifo d stdout`},
		"finalized":     {script: `checkmuxer begin d; checkmuxer finalize; checkmuxer fifo d stdout`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)
			if tt.refused {
				fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/octo/repo/check-runs", Status: http.StatusForbidden})
			}

			res := spec.Shell(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, tt.script)

			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "d: no open check run from begin --fifo, so this stdout only goes to the job log")
		})
	}
}

func TestFifoAfterTheCollectorDiedSendsOutputToTheJobLog(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct{ signal, fifo, warned string }{
		"stopped": {signal: "TERM", fifo: "its collector has stopped"},
		"killed": {
			signal: "KILL", fifo: "its collector died",
			warned: "the collector exited without recording that it stopped",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res, fake := shell(t, `
				checkmuxer begin --fifo d
				`+jobDir+`pid=$(sed -n 's/.*"pid":\([0-9]*\).*/\1/p' "$job/journal.jsonl")
				kill -`+tt.signal+` "$pid"
				# A zombie, not yet reaped, has exited too.
				while kill -0 "$pid" 2>/dev/null && ! grep -qs ") Z " "/proc/$pid/stat"; do sleep 0.05; done
				checkmuxer fifo d stdout
				checkmuxer begin --fifo --eval d
				checkmuxer end d 0 && checkmuxer end d 0
			`)

			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "/dev/stdout\n", "trap ")
			wantContains(t, "stderr", res.Stderr,
				"d: the check is open, but "+tt.fifo+", so this stdout only goes to the job log")
			wantLacks(t, "stdout", res.Stdout, "exec 3>&1")
			wantLacks(t, "stderr", res.Stderr, "didn't stop")

			if tt.warned != "" {
				wantContains(t, "stderr", res.Stderr, tt.warned)
			} else {
				wantLacks(t, "stderr", res.Stderr, "without recording")
			}

			if run := onlyCheckRun(t, fake); run.Status != "completed" {
				t.Errorf("check run = %+v", run)
			}
		})
	}
}

func TestFifoTakesACollectorOnAnotherHostAsRunning(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_SCOPE", "s")
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "other"), 0)

	records, _ := spec.Journal(t, env)
	res := spec.Shell(t, spec.Options{Env: env}, jobDir+`cat >>"$job/journal.jsonl" <<'END'
`+journalLines(t,
		state.Record{Event: state.EventOpened, Key: "k", Name: "d", Scope: records[0].Scope, Member: "m", FIFO: true},
		state.Record{Event: state.EventCollector, Key: "k", PID: 1, Host: "elsewhere"},
	)+`END
checkmuxer fifo d stdout`)

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "/sessions/k/stdout\n")
}

func TestFifoSaysACollectorHasNotStarted(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_SCOPE", "s")
	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "other"), 0)

	records, _ := spec.Journal(t, env)
	res := spec.Shell(t, spec.Options{Env: env}, jobDir+`cat >>"$job/journal.jsonl" <<'END'
`+journalLines(t,
		state.Record{Event: state.EventOpened, Key: "k", Name: "d", Scope: records[0].Scope, Member: "m", FIFO: true},
		state.Record{Event: state.EventCreated, Key: "k", CheckRunID: 2},
	)+`END
checkmuxer fifo d stdout`)

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "/dev/stdout\n")
	wantContains(t, "stderr", res.Stderr,
		"d: the check is open, but its collector hasn't started, so this stdout only goes to the job log")
}

func TestEndWarnsOfACollectorItCantStop(t *testing.T) {
	t.Parallel()

	// The journal names another process as the collector; the real one
	// stops when the shell exits.
	for name, tt := range map[string]struct {
		pid    string
		warned []string
	}{
		"one it may not signal": {
			pid:    "pid=1",
			warned: []string{"could not stop the collector: operation not permitted", "exited without recording"},
		},
		"one that stays": {
			pid: `sh -c 'trap "" TERM; touch "$HOME/ready"; exec sleep 30' >/dev/null 2>&1 & pid=$!
				until [ -e "$HOME/ready" ]; do sleep 0.05; done`,
			warned: []string{"the collector didn't stop, so some output may be missing"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if name == "one it may not signal" {
				// Else end, and the kill below, would signal it.
				if !errors.Is(unix.Kill(1, 0), unix.EPERM) {
					t.Skip("process 1 may be signalled here")
				}
			}

			res, fake := shell(t, `
				checkmuxer begin --fifo d
				`+tt.pid+`
				`+jobDir+`grep '"event":"collector"' "$job/journal.jsonl" | sed "s/\"pid\":[0-9]*/\"pid\":$pid/" >>"$job/journal.jsonl"
				checkmuxer end d 0
				rc=$?
				kill -9 "$pid" 2>/dev/null
				exit $rc
			`)

			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, tt.warned...)

			if run := onlyCheckRun(t, fake); run.Status != "completed" {
				t.Errorf("check run = %+v", run)
			}
		})
	}
}

func TestBeginEvalNamesCheckmuxerByPathUnlessPATHFindsIt(t *testing.T) {
	t.Parallel()

	// checkmuxer prints its own path as the system finds it, which on Linux
	// has symlinks resolved, and on macOS does when run by the resolved path.
	binary, err := filepath.EvalSymlinks(spec.Binary())
	if err != nil {
		t.Fatal(err)
	}

	for name, tt := range map[string]struct {
		// path is PATH; empty keeps the tests', which finds checkmuxer.
		path  string
		other bool
		want  string
	}{
		"on PATH":         {want: "; checkmuxer end d "},
		"not on PATH":     {path: "/usr/bin:/bin", want: binary},
		"another on PATH": {other: true, want: binary},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := spec.ActionsEnv(t, spec.Fake(t))
			opts := spec.Options{Env: env}

			if tt.path != "" {
				opts.Env = env.With("PATH", tt.path)
			}

			if tt.other {
				opts.Path = []string{otherCheckmuxer(t)}
			}

			res := spec.Run(t, opts, binary, "begin", "--fifo", "--eval", "--job-log", "at-end", "d")
			waitForCollectors(t, env)

			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, tt.want)
		})
	}
}

func TestCollectWithoutFIFOsRecordsWhy(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "collect", "--dir", dir, "--key", "k", "--scope", "s")

	wantExit(t, res, 1)

	records, errs := state.Journal{Dir: dir}.Read()
	if len(errs) != 0 || len(records) != 1 || records[0].Event != state.EventCollectorStopped || records[0].Error == "" {
		t.Errorf("records = %+v, errors %v, want the collector stopped, with why", records, errs)
	}
}

func TestARefusedBeginGivesTheScopeOfTheOpenCheck(t *testing.T) {
	t.Parallel()

	res, fake := shell(t, `
		eval "$(checkmuxer begin --fifo --eval first)"
		export CHECKMUXER_SCOPE=other
		eval "$(checkmuxer begin --fifo --eval second)" || true
	`)

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, `; CHECKMUXER_SCOPE='' `)

	if run := onlyCheckRun(t, fake); run.Name != "first" {
		t.Errorf("check run = %+v, want only first", run)
	}
}

func TestABeginThatCantLockStillRefusesASecondInTheShell(t *testing.T) {
	t.Parallel()

	res, fake := shell(t, `
		eval "$(checkmuxer begin --fifo --eval first)"
		fifo="$(checkmuxer fifo first stdout)"
		lock="${fifo%/sessions/*}/lock"
		rm "$lock"
		mkdir "$lock"
		eval "$(checkmuxer begin --fifo --eval second)" || true
		rmdir "$lock"
	`)

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, `the check "first" open`)

	if run := onlyCheckRun(t, fake); run.Conclusion != "success" {
		t.Errorf("check run = %+v, want first to succeed", run)
	}
}

func TestARefusedBeginRestoresNothingWhenTheShellWasNotRedirected(t *testing.T) {
	t.Parallel()

	res, _ := shell(t, `
		checkmuxer begin other
		`+jobDir+`mv "$job/sessions" "$job/kept"; touch "$job/sessions"
		eval "$(checkmuxer begin --fifo --eval first)"
		eval "$(checkmuxer begin --fifo --eval second)" || true
		rm "$job/sessions"; mv "$job/kept" "$job/sessions"
	`)

	wantContains(t, "stderr", res.Stderr, `the check "first" open`, "run: rc=$?; trap - EXIT; ")
	wantLacks(t, "stderr", res.Stderr, "exec >&3")
}

func TestARefusedBeginSuggestsNoEndWhileAPlainOneIsOpen(t *testing.T) {
	t.Parallel()

	res, _ := shell(t, `
		eval "$(checkmuxer begin --fifo --eval first)"
		checkmuxer begin first
		eval "$(checkmuxer begin --fifo --eval second)" || true
		checkmuxer end first 0
	`)

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "only once the begin without --eval has had its end")
	wantLacks(t, "stderr", res.Stderr, "run: rc=")
}
