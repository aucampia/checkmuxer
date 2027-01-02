package spec_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// The code that begin --eval prints keeps the traps the script already has.

var evalModes = []struct{ name, eval string }{
	{"fifo", `eval "$(checkmuxer begin --fifo --eval lint)"` + "\n"},
	{"plain", `eval "$(checkmuxer begin --eval lint)"` + "\n"},
}

var nestings = []struct {
	name string
	wrap func(script string) string
}{
	{"script", func(script string) string { return script }},
	{"subshell", func(script string) string { return "(\n" + script + ")\n" }},
}

// forEachEval runs test in each shell, with each form of --eval, in the script
// itself and in a subshell. The script it is given starts with eval.
func forEachEval(t *testing.T, test func(t *testing.T, shell []string, eval string, wrap func(string) string)) {
	t.Helper()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		for _, mode := range evalModes {
			for _, n := range nestings {
				t.Run(mode.name+", "+n.name, func(t *testing.T) {
					t.Parallel()
					test(t, shell, mode.eval, n.wrap)
				})
			}
		}
	})
}

func shellArgs(shell []string, script string) []string {
	return append(append([]string{}, shell...), "-c", script)
}

func readOut(t *testing.T, dir string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(dir, "out"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	return string(data)
}

func wantCheck(t *testing.T, fake *githubfake.Server, conclusion string) githubfake.CheckRun {
	t.Helper()

	run := onlyCheckRun(t, fake)
	if run.Status != "completed" || run.Conclusion != conclusion {
		t.Errorf("check run = %+v, want %s", run, conclusion)
	}

	return run
}

func TestEvalRunsTheScriptsExitTrapAfterEnd(t *testing.T) {
	t.Parallel()

	// A body of several lines, with both kinds of quote.
	const trap = `trap 'echo "theirs: $?" >>out
echo '\''printed by the trap'\''' EXIT
`

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, c := range []struct {
			name, trap, body, out, conclusion string
			code                              int
		}{
			{"passes", trap, "echo body\n", "theirs: 0\n", "success", 0},
			{"fails", trap, "set -e\nfalse\n", "theirs: 1\n", "failure", 1},
			{"the trap exits", `trap 'echo "theirs: $?" >>out; exit 7' EXIT` + "\n", "set -eu\n(exit 3)\n", "theirs: 3\n", "failure", 7},
			{"the trap exits with its $?", `trap 'rc=$?; echo printed by the trap; exit $rc' EXIT` + "\n", "exit 4\n", "", "failure", 4},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				dir := t.TempDir()
				script := wrap(c.trap + eval + c.body)
				res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

				if res.ExitCode != c.code {
					t.Errorf("result = %+v, want exit code %d", res, c.code)
				}

				if got := readOut(t, dir); got != c.out {
					t.Errorf("the trap wrote %q, want %q", got, c.out)
				}

				run := wantCheck(t, fake, c.conclusion)
				if strings.Contains(run.Output.Text, "printed by the trap") {
					t.Errorf("output text = %q, want the trap run after end", run.Output.Text)
				}

				if c.name != "fails" && !strings.Contains(res.Stdout+res.Stderr, "printed by the trap") && c.name != "the trap exits" {
					t.Errorf("result = %+v, want what the trap printed", res)
				}
			})
		}
	})
}

func TestEvalsExitTrapCanStopABackgroundJob(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		fake := spec.Fake(t)
		dir := t.TempDir()
		script := wrap(`trap 'kill $job; wait $job || :; echo stopped >>out' EXIT
` + eval + `sleep 20 >/dev/null 2>&1 &
job=$!
`)
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

		if res.TimedOut || res.ExitCode != 0 || readOut(t, dir) != "stopped\n" {
			t.Errorf("result = %+v, out %q, want the job stopped", res, readOut(t, dir))
		}

		wantCheck(t, fake, "success")
	})
}

// untilGo waits, in short sleeps between which a shell runs its traps, for the
// file go. It is bounded.
const untilGo = `sh -c 'echo $PPID' >pid; : >ready
i=0; while [ ! -e go ] && [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done
[ -e go ] || exit 9
`

func TestEvalRunsTheScriptsSignalTraps(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, s := range trapSignals {
			for _, c := range []struct {
				name, trap, out, conclusion string
				code                        int
			}{
				{"exits", `trap 'echo got >>out; exit 5' %s`, "got\nexit 5\n", "cancelled", 5},
				{"carries on", `trap 'echo got >>out' %s`, "got\nexit 0\n", "cancelled", 0},
				{"ignores", `trap '' %s`, "exit 0\n", "success", 0},
			} {
				t.Run(s.name+", "+c.name, func(t *testing.T) {
					t.Parallel()

					fake := spec.Fake(t)
					script := wrap("trap 'echo \"exit $?\" >>out' EXIT\n" +
						strings.Replace(c.trap, "%s", s.name, 1) + "\n" + eval + untilGo)
					proc, dir := ready(t, spec.ActionsEnv(t, fake), shellArgs(shell, script)...)

					signalPID(t, filepath.Join(dir, "pid"), s.sig)

					if c.name != "ignores" {
						spec.WaitForFile(t, filepath.Join(dir, "out"))
					}

					if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o600); err != nil {
						t.Fatal(err)
					}

					res := proc.Wait()
					if res.TimedOut || res.ExitCode != c.code || readOut(t, dir) != c.out {
						t.Errorf("result = %+v, out %q, want exit code %d and %q", res, readOut(t, dir), c.code, c.out)
					}

					wantCheck(t, fake, c.conclusion)
				})
			}
		}
	})
}

// A trap that resets itself and has the shell die of the signal, as a program
// that cleans up should. Plain sh runs no EXIT trap then, so finalize cancels
// the check.
func TestEvalWithATrapThatEndsByTheSignal(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake)
		script := wrap(`trap 'echo got >>out; trap - INT; kill -INT "$(cat pid)"' INT
` + eval + untilGo)
		proc, dir := ready(t, env, shellArgs(shell, script)...)

		signalPID(t, filepath.Join(dir, "pid"), syscall.SIGINT)
		proc.Wait()

		if readOut(t, dir) != "got\n" {
			t.Errorf("out = %q, want the trap run", readOut(t, dir))
		}

		if shell[0] != "bash" {
			if res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize"); res.ExitCode != 0 {
				t.Fatalf("finalize = %+v", res)
			}
		}

		wantCheck(t, fake, "cancelled")
	})
}

// bash lists the parent's traps in a subshell, where they don't run.
func TestEvalInASubshellLeavesTheParentsTrapsAlone(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		for _, mode := range evalModes {
			t.Run(mode.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				dir := t.TempDir()
				script := "trap 'echo parent >>out' EXIT\n(\n" + mode.eval + ")\necho after >>out\n"
				res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

				if res.ExitCode != 0 || readOut(t, dir) != "after\nparent\n" {
					t.Errorf("result = %+v, out %q, want the parent's trap run once, by it", res, readOut(t, dir))
				}

				wantCheck(t, fake, "success")
			})
		}
	})
}

func TestEvalWithoutFIFORedirectsNothing(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)
	res := spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "--eval", "lint")

	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "trap") || strings.Contains(res.Stdout, "exec 3>&1") {
		t.Errorf("begin --eval = %+v, want traps and no redirect", res)
	}

	local := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "begin", "--eval", "lint")
	if local.ExitCode != 0 || local.Stdout != "" {
		t.Errorf("begin --eval outside Actions = %+v, want nothing printed", local)
	}
}

func TestASecondEvalWithoutFIFOIsRefused(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		fake := spec.Fake(t)
		script := `set -e
eval "$(checkmuxer begin --eval first)"
eval "$(checkmuxer begin --eval second)"
echo not reached
`
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, shellArgs(shell, script)...)

		if res.ExitCode == 0 || strings.Contains(res.Stdout, "not reached") ||
			!strings.Contains(res.Stdout+res.Stderr, `already has the check "first" open`) {
			t.Errorf("result = %+v, want the second refused", res)
		}

		if run := onlyCheckRun(t, fake); run.Name != "first" || run.Conclusion != "failure" {
			t.Errorf("check run = %+v, want first, failed", run)
		}
	})
}

// The command a refused eval names ends the first check, and leaves the
// script's own EXIT trap to run.
func TestEndingAnEvalCheckByHandKeepsTheScriptsExitTrap(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		fake := spec.Fake(t)
		dir := t.TempDir()
		script := `trap 'echo theirs >>out' EXIT
eval "$(checkmuxer begin --eval first)"
eval "$(checkmuxer begin --eval second)" || :
rc=$?; trap "${_checkmuxer_exit:--}" EXIT; checkmuxer end first "$rc"
echo ended >>out
`
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

		if res.ExitCode != 0 || readOut(t, dir) != "ended\ntheirs\n" {
			t.Errorf("result = %+v, out %q", res, readOut(t, dir))
		}

		wantCheck(t, fake, "success")
	})
}

// A shell that ended its check itself keeps its own traps for the next one,
// and none of the ended check's.
func TestAnotherEvalKeepsOnlyTheScriptsTraps(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, c := range []struct{ name, traps, out string }{
			{"none", "", ""},
			{"its own", "trap 'echo theirs >>out' EXIT; trap 'echo int >>out' INT\n", "theirs\n"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				dir := t.TempDir()
				script := wrap("set -e\n" + c.traps + eval +
					"{ true >&3; } 2>/dev/null && exec >&3 2>&4 3>&- 4>&-\ncheckmuxer end lint 0\n" + eval)
				res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

				if res.ExitCode != 0 || readOut(t, dir) != c.out {
					t.Errorf("result = %+v, out %q, want %q", res, readOut(t, dir), c.out)
				}

				runs := fake.CheckRuns()
				if len(runs) != 2 || runs[0].Conclusion != "success" || runs[1].Conclusion != "success" {
					t.Errorf("check runs = %+v, want two successes", runs)
				}
			})
		}
	})
}

// A script that passes with its trap does so with checkmuxer, though the trap
// ends on a test that fails.
func TestEvalsTrapsMayEndOnAFailedTestUnderSetE(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		fake := spec.Fake(t)
		script := wrap("set -e\ntrap '[ -n \"\" ] && echo no' EXIT\n" + eval + "true\n")
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, shellArgs(shell, script)...)

		if res.ExitCode != 0 {
			t.Errorf("result = %+v, want exit code 0", res)
		}

		wantCheck(t, fake, "success")
	})
}

// The script's EXIT trap runs even when end fails, or a signal stops it, as a
// function in place of checkmuxer stands in for.
func TestEvalsExitTrapRunsWhenEndFails(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, c := range []struct{ name, end string }{
			{"fails", "return 9"},
			{"is interrupted", `sh -c 'kill -INT $PPID'; return 130`},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				dir := t.TempDir()
				script := wrap("set -e\ntrap 'echo theirs >>out' EXIT\n" + eval +
					"checkmuxer() { " + c.end + "; }\n")
				res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

				if res.ExitCode == 0 || readOut(t, dir) != "theirs\n" {
					t.Errorf("result = %+v, out %q, want the trap run and a failure", res, readOut(t, dir))
				}
			})
		}
	})
}

// The command a refused eval names restores the shell's own EXIT trap, not
// its parent's.
func TestEndingASubshellsCheckByHandLeavesTheParentsExitTrap(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		fake := spec.Fake(t)
		dir := t.TempDir()
		script := `trap 'echo parent >>out' EXIT
eval "$(checkmuxer begin --eval parent)"
(
eval "$(checkmuxer begin --eval first)"
eval "$(checkmuxer begin --eval second)" || :
rc=$?; trap "${_checkmuxer_exit:--}" EXIT; checkmuxer end first "$rc"
)
echo after >>out
`
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

		if res.ExitCode != 0 || readOut(t, dir) != "after\nparent\n" {
			t.Errorf("result = %+v, out %q, want the parent's trap run once, by it", res, readOut(t, dir))
		}
	})
}

// A subshell's own URG trap, the signal eval resets to list its traps, is kept.
func TestEvalKeepsASubshellsURGTrap(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		fake := spec.Fake(t)
		dir := t.TempDir()
		script := `(
trap 'echo urg >>out' URG
eval "$(checkmuxer begin --eval lint)"
sh -c 'kill -URG $PPID'
)
`
		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: dir}, shellArgs(shell, script)...)

		if res.ExitCode != 0 || readOut(t, dir) != "urg\n" {
			t.Errorf("result = %+v, out %q", res, readOut(t, dir))
		}
	})
}

// In bash, a script a signal stops dies of it, though its EXIT trap exits.
// Plain sh runs no EXIT trap for a shell that dies, so exits as the trap says.
func TestAnExitTrapThatExitsLeavesBashToDieOfTheSignal(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, s := range trapSignals {
			t.Run(s.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				script := wrap(`trap 'rc=$?; echo "$rc" >>out; exit $rc' EXIT
` + eval + untilGo)
				subshell := strings.HasPrefix(script, "(")

				if subshell {
					script += "echo \"ended by $?\"\n"
				}

				proc, dir := ready(t, spec.ActionsEnv(t, fake), shellArgs(shell, script)...)

				signalPID(t, filepath.Join(dir, "pid"), s.sig)
				res := proc.Wait()
				code := 128 + int(s.sig)

				switch {
				case subshell:
					if !strings.Contains(res.Stdout, fmt.Sprintf("ended by %d\n", code)) {
						t.Errorf("result = %+v, want the subshell ended by %d", res, code)
					}
				case shell[0] == "bash":
					wantEndedBy(t, res, s.sig)
				case res.ExitCode != code:
					t.Errorf("result = %+v, want exit code %d", res, code)
				}

				if got := readOut(t, dir); got != fmt.Sprintf("%d\n", code) {
					t.Errorf("the trap saw %q, want %d", got, code)
				}

				wantCheck(t, fake, "cancelled")
			})
		}
	})
}

// A signal while end runs isn't lost as success, though the script's EXIT trap
// exits with its $?.
func TestASignalDuringEndIsInTheStatusAnExitTrapSees(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		fake := spec.Fake(t)
		script := wrap("trap 'exit $?' EXIT\n" + eval + "checkmuxer() { sh -c 'kill -INT $PPID'; }\n")
		if strings.HasPrefix(script, "(") {
			script += "exit $?\n"
		}

		res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, shellArgs(shell, script)...)

		if res.ExitCode != 130 && res.Signal != syscall.SIGINT {
			t.Errorf("result = %+v, want 130 or SIGINT", res)
		}
	})
}

// A script whose traps can't be read still ends its check.
func TestEvalTrapsThatCantReadTheListStillEndTheCheck(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "eval-traps", "--", "/nonexistent/traps", "lint")

	if res.ExitCode == 0 || !strings.Contains(res.Stdout, "end lint") || !strings.HasSuffix(res.Stdout, "false\n") {
		t.Errorf("result = %+v, want the traps that end the check, then false", res)
	}
}

// A shell that joined a check with a plain eval wasn't redirected, so the
// command a refused second eval names puts no streams back.
func TestEndingAPlainEvalInAFIFOCheckRedirectsNothing(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	script := `eval "$(checkmuxer begin --fifo --eval first)"
(
eval "$(checkmuxer begin --eval first)"
eval "$(checkmuxer begin --eval second)"
)
`
	res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, "bash", "-c", script)
	said := res.Stdout + res.Stderr

	if !strings.Contains(said, "To end that one sooner, run: ") || strings.Contains(said, "exec >&3") {
		t.Errorf("result = %+v, want a command that redirects nothing", res)
	}
}

// A signal trap that drops the EXIT trap drops checkmuxer's, so finalize
// cancels the check. One that leaves EXIT out of its trap - ends it.
func TestASignalTrapThatResetsTraps(t *testing.T) {
	t.Parallel()

	forEachEval(t, func(t *testing.T, shell []string, eval string, wrap func(string) string) {
		t.Helper()

		for _, c := range []struct {
			name, reset string
			ended       bool
		}{{"EXIT too", "trap - EXIT INT TERM", false}, {"the signals only", "trap - INT TERM", true}} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				fake := spec.Fake(t)
				env := spec.ActionsEnv(t, fake)
				script := wrap("cleanup() { " + c.reset + "; exit 1; }\ntrap cleanup INT TERM\n" + eval + untilGo)
				proc, dir := ready(t, env, shellArgs(shell, script)...)

				signalPID(t, filepath.Join(dir, "pid"), syscall.SIGINT)

				if res := proc.Wait(); res.TimedOut || res.ExitCode != 1 {
					t.Errorf("result = %+v, want exit code 1", res)
				}

				if run := onlyCheckRun(t, fake); (run.Status == "completed") != c.ended {
					t.Errorf("check run = %+v, want completed by the script: %t", run, c.ended)
				}

				if !c.ended {
					if res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize"); res.ExitCode != 0 {
						t.Fatalf("finalize = %+v", res)
					}
				}

				wantCheck(t, fake, "cancelled")
			})
		}
	})
}

// The trap finds the check where begin put it, whatever the script's own
// variables and directory are by then.
func TestTheEvalTrapEndsTheCheckWhereItWasBegun(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ name, script, want string }{
		{"a namespace for begin alone", `eval "$(CHECKMUXER_NAMESPACE=linux checkmuxer begin --eval lint)"`, "linux/lint"},
		{"a namespace exported afterwards", `eval "$(CHECKMUXER_NAMESPACE=a checkmuxer begin --eval lint)"; export CHECKMUXER_NAMESPACE=a`, "a/lint"},
		{"a state directory for begin alone", `eval "$(CHECKMUXER_STATE_DIR=st checkmuxer begin --eval lint)"`, "lint"},
		{"a relative state directory", `export CHECKMUXER_STATE_DIR=st; eval "$(checkmuxer begin --eval lint)"; mkdir sub; cd sub`, "lint"},
		{"the default state directory", `unset CHECKMUXER_STATE_DIR RUNNER_TEMP; eval "$(checkmuxer begin --eval lint)"; mkdir sub; cd sub`, "lint"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fake := spec.Fake(t)

			res := spec.Run(t, spec.Options{Env: spec.ActionsEnv(t, fake), Dir: t.TempDir()}, "bash", "-ec", tt.script)
			if res.ExitCode != 0 {
				t.Fatalf("result = %+v", res)
			}

			if run := onlyCheckRun(t, fake); run.Name != tt.want || run.Conclusion != "success" {
				t.Errorf("check run = %+v, want %s to have succeeded: %+v", run, tt.want, res)
			}
		})
	}
}
