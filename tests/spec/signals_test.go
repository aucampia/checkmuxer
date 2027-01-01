package spec_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// checkmuxer in front of a command, or in a script, leaves signals to work as
// they do without it.

type signal struct {
	name string
	sig  syscall.Signal
}

var sentSignals = []signal{
	{"HUP", syscall.SIGHUP},
	{"INT", syscall.SIGINT},
	{"QUIT", syscall.SIGQUIT},
	{"TERM", syscall.SIGTERM},
	{"USR1", syscall.SIGUSR1},
	{"USR2", syscall.SIGUSR2},
	{"ALRM", syscall.SIGALRM},
}

// place is where checkmuxer runs: outside GitHub Actions, or in a job.
type place struct {
	name string
	env  func(t *testing.T) (spec.Env, *githubfake.Server)
}

var places = []place{
	{"outside Actions", func(t *testing.T) (spec.Env, *githubfake.Server) {
		t.Helper()

		return spec.LocalEnv(t), nil
	}},
	{"in a job", func(t *testing.T) (spec.Env, *githubfake.Server) {
		t.Helper()

		fake := spec.Fake(t)

		return spec.ActionsEnv(t, fake), fake
	}},
}

// waiting is a command, for sh, that leaves the file ready once it can be
// signalled and then waits for one.
const waiting = `: >ready; exec sleep 20`

// running waits, for a shell with traps set, which run between its sleeps.
// It is bounded, so a signal that never arrives fails the test, not hangs it.
const running = `: >ready; i=0; while [ $i -lt 400 ]; do sleep 0.05; i=$((i+1)); done; exit 9`

// ready starts argv in a directory of its own and waits for its command to be
// ready.
func ready(t *testing.T, env spec.Env, argv ...string) (*spec.Process, string) {
	t.Helper()

	dir := t.TempDir()
	proc := spec.Start(t, spec.Options{Env: env, Dir: dir}, argv...)
	spec.WaitForFile(t, filepath.Join(dir, "ready"))

	return proc, dir
}

func send(t *testing.T, proc *spec.Process, toGroup bool, sig syscall.Signal) {
	t.Helper()

	deliver := proc.Signal
	if toGroup {
		deliver = proc.SignalGroup
	}

	if err := deliver(sig); err != nil {
		t.Fatal(err)
	}
}

func underRun(script string) []string {
	return []string{spec.Binary(), "run", "--name", "lint", "--", "sh", "-c", script}
}

func forEachSignal(t *testing.T, test func(t *testing.T, p place, s signal, toGroup bool)) {
	t.Helper()

	for _, p := range places {
		for _, s := range sentSignals {
			for _, toGroup := range []bool{false, true} {
				to := "the process"
				if toGroup {
					to = "its group"
				}

				t.Run(fmt.Sprintf("%s, %s to %s", p.name, s.name, to), func(t *testing.T) {
					t.Parallel()
					test(t, p, s, toGroup)
				})
			}
		}
	}
}

// wantEndedBy is that res ended as a command that sig killed. Go can't die of
// every signal itself, and a /bin/sh that ignores SIGQUIT leaves run to exit
// with the code a shell gives it.
func wantEndedBy(t *testing.T, res spec.Result, sig syscall.Signal) {
	t.Helper()

	asExit := sig == syscall.SIGQUIT && res.ExitCode == 128+int(sig)
	if res.TimedOut || res.Signal != sig && !asExit {
		t.Errorf("result = %+v, want it ended by %v", res, sig)
	}
}

func TestRunEndsByTheSignalThatStopsItsCommand(t *testing.T) {
	t.Parallel()

	forEachSignal(t, func(t *testing.T, p place, s signal, toGroup bool) {
		t.Helper()

		env, fake := p.env(t)

		bare, _ := ready(t, env, "sh", "-c", waiting)
		bare.SignalUntilExit(t, bare.SignalGroup, s.sig)

		if res := bare.Wait(); res.Signal != s.sig {
			t.Fatalf("the bare command = %+v, want it killed by %v", res, s.sig)
		}

		proc, _ := ready(t, env, underRun(waiting)...)
		deliver := proc.Signal
		if toGroup {
			deliver = proc.SignalGroup
		}

		proc.SignalUntilExit(t, deliver, s.sig)
		wantEndedBy(t, proc.Wait(), s.sig)

		if fake == nil {
			return
		}

		conclusion := "failure"
		if s.sig == syscall.SIGHUP || s.sig == syscall.SIGINT || s.sig == syscall.SIGTERM {
			conclusion = "cancelled"
		}

		if run := onlyCheckRun(t, fake); run.Status != "completed" || run.Conclusion != conclusion {
			t.Errorf("check run = %+v, want %s", run, conclusion)
		}
	})
}

// A command that handles a signal gets it from run too, and run doesn't end
// before it: once for one sent to run alone.
func TestRunPassesSignalsOnToItsCommand(t *testing.T) {
	t.Parallel()

	forEachSignal(t, func(t *testing.T, p place, s signal, toGroup bool) {
		t.Helper()

		env, _ := p.env(t)

		finish := signal{"USR2", syscall.SIGUSR2}
		if s == finish {
			finish = signal{"USR1", syscall.SIGUSR1}
		}

		script := fmt.Sprintf(`trap 'echo got; : >got' %s; trap 'exit 7' %s; %s`, s.name, finish.name, running)
		proc, dir := ready(t, env, underRun(script)...)

		send(t, proc, toGroup, s.sig)
		spec.WaitForFile(t, filepath.Join(dir, "got"))
		proc.SignalUntilExit(t, proc.Signal, finish.sig)

		res := proc.Wait()
		if res.TimedOut || res.ExitCode != 7 {
			t.Fatalf("result = %+v, want the command's exit code 7", res)
		}

		// A signal to the group reaches the command itself too.
		if n := strings.Count(res.Stdout, "got\n"); n < 1 || n > 2 || !toGroup && n != 1 {
			t.Errorf("the command got %s %d times", s.name, n)
		}
	})
}

func TestRunEndsByTheSignalItsCommandDiesOf(t *testing.T) {
	t.Parallel()

	for _, s := range []signal{
		{"HUP", syscall.SIGHUP},
		{"KILL", syscall.SIGKILL},
		{"PIPE", syscall.SIGPIPE},
		{"TERM", syscall.SIGTERM},
		{"USR1", syscall.SIGUSR1},
	} {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			for _, p := range places {
				env, _ := p.env(t)
				res := spec.Run(t, spec.Options{Env: env}, underRun("kill -"+s.name+" $$")...)
				wantEndedBy(t, res, s.sig)
			}
		})
	}
}

// A terminal's Ctrl-C reaches run and its command alike.
func TestACtrlCReachesTheCommandOfRunOnce(t *testing.T) {
	t.Parallel()

	for _, p := range places {
		for _, stdin := range []string{"", " </dev/null"} {
			t.Run(p.name+stdin, func(t *testing.T) {
				t.Parallel()

				env, _ := p.env(t)
				dir := t.TempDir()
				command := `trap 'echo got; : >got' INT; trap 'exit 7' USR1; ` + running
				proc, terminal := spec.StartOnTerminal(t, spec.Options{Env: env, Dir: dir},
					"sh", "-c", `exec "$0" run -- sh -c "$1"`+stdin, spec.Binary(), command)
				spec.WaitForFile(t, filepath.Join(dir, "ready"))

				terminal.CtrlC(t)
				spec.WaitForFile(t, filepath.Join(dir, "got"))
				proc.SignalUntilExit(t, proc.Signal, syscall.SIGUSR1)

				if res := proc.Wait(); res.ExitCode != 7 || strings.Count(res.Stdout, "got\n") != 1 {
					t.Errorf("result = %+v, want the command to get SIGINT once", res)
				}
			})
		}
	}
}

// On a terminal, run takes the first SIGINT to be the terminal's, and passes
// on those sent again.
func TestARepeatedSIGINTReachesTheCommandOfRunOnATerminal(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	command := `trap 'exit 8' INT; trap ': >marked' USR1; ` + running
	proc, _ := spec.StartOnTerminal(t, spec.Options{Env: spec.LocalEnv(t), Dir: dir}, underRun(command)...)
	spec.WaitForFile(t, filepath.Join(dir, "ready"))

	send(t, proc, false, syscall.SIGINT)
	send(t, proc, false, syscall.SIGUSR1)
	spec.WaitForFile(t, filepath.Join(dir, "marked"))

	if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
		t.Fatal(err)
	}

	send(t, proc, false, syscall.SIGINT)

	if res := proc.Wait(); res.ExitCode != 8 {
		t.Errorf("result = %+v, want the second SIGINT passed on", res)
	}
}

// bash stops a script at a Ctrl-C only when the command it waited for died
// of it.
func TestACtrlCStopsABashScriptAroundRun(t *testing.T) {
	t.Parallel()
	spec.Require(t, "bash")

	for _, p := range places {
		for _, onTerminal := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, on a terminal %t", p.name, onTerminal), func(t *testing.T) {
				t.Parallel()

				env, _ := p.env(t)
				dir := t.TempDir()
				argv := []string{"bash", "-c", `"$0" run -- sh -c "$1"; echo carried on`, spec.Binary(), waiting}
				opts := spec.Options{Env: env, Dir: dir}

				var proc *spec.Process

				if onTerminal {
					var terminal spec.Terminal

					proc, terminal = spec.StartOnTerminal(t, opts, argv...)
					spec.WaitForFile(t, filepath.Join(dir, "ready"))
					terminal.CtrlC(t)
				} else {
					proc = spec.Start(t, opts, argv...)
					spec.WaitForFile(t, filepath.Join(dir, "ready"))
					send(t, proc, true, syscall.SIGINT)
				}

				res := proc.Wait()
				wantEndedBy(t, res, syscall.SIGINT)

				if strings.Contains(res.Stdout, "carried on") {
					t.Errorf("stdout = %q, want the script stopped", res.Stdout)
				}
			})
		}
	}
}

func TestRunRunsAScriptWithoutAHashBangAsAShellDoes(t *testing.T) {
	t.Parallel()

	script := filepath.Join(t.TempDir(), "script")

	if err := os.WriteFile(script, []byte("echo \"$0 $*\"\nexit 5\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, p := range places {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()

			env, _ := p.env(t)
			bare := spec.Run(t, spec.Options{Env: env}, "bash", "-c", `"$0" a b`, script)
			res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", script, "a", "b")

			if res.ExitCode != bare.ExitCode || res.Stdout != bare.Stdout {
				t.Errorf("run = %+v, want as the shell ran it: %+v", res, bare)
			}
		})
	}
}

// What a command prints while it stops is kept.
func TestTeeOutlastsItsCommand(t *testing.T) {
	t.Parallel()

	for _, p := range places {
		for _, s := range sentSignals[:4] {
			t.Run(p.name+", "+s.name, func(t *testing.T) {
				t.Parallel()

				env, fake := p.env(t)
				// The shell outlasts the signal, which is back to its default
				// in the pipeline.
				script := `checkmuxer begin lint
trap : ` + s.name + `
sh -c 'trap "echo cleaned up; exit 0" ` + s.name + `; echo started; ` + running + `' | checkmuxer tee lint
checkmuxer end lint 0`
				proc, _ := ready(t, env, "sh", "-c", script)
				// Once tee has copied a line, it is past starting up.
				proc.WaitForStdout(t, regexp.MustCompile("started"))
				send(t, proc, true, s.sig)

				if res := proc.Wait(); res.TimedOut || !strings.Contains(res.Stdout, "cleaned up") {
					t.Errorf("result = %+v, want what the command printed as it stopped", res)
				}

				if fake != nil {
					if run := onlyCheckRun(t, fake); !strings.Contains(run.Output.Text, "cleaned up") {
						t.Errorf("output text = %q, want what the command printed as it stopped", run.Output.Text)
					}
				}
			})
		}
	}
}

// The EXIT trap of the scripts that docs/tools/ shows, with pid the shell's
// own process.
func exitTrap(end, pid string) string {
	return `trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'rc=$?; ` + end + ` "$rc"; case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) ` +
		pid + ` ;; esac' EXIT
`
}

// A shell without BASHPID asks a child for its parent.
const ownPID = `"${BASHPID:-$(exec sh -c '\''echo $PPID'\'')}"`

// trapStyle is a way for a script to end its check from a trap, run with pid
// the shell's own process.
type trapStyle struct {
	name  string
	begin func(pid string) string
}

var trapStyles = []trapStyle{
	{"bracketed", func(pid string) string {
		return "checkmuxer begin lint\n" + exitTrap("checkmuxer end lint", pid)
	}},
	{"eval", func(string) string {
		return `eval "$(checkmuxer begin --fifo --eval lint)"` + "\n"
	}},
}

var shells = [][]string{{"bash"}, {"bash", "--posix"}, {"busybox", "sh"}, {"dash"}}

func forEachShell(t *testing.T, test func(t *testing.T, shell []string)) {
	t.Helper()

	for _, shell := range shells {
		t.Run(strings.Join(shell, " "), func(t *testing.T) {
			t.Parallel()

			if runtime.GOOS != "linux" && shell[0] != "bash" {
				t.Skip("plain sh scripts are tested on Linux only")
			}

			spec.Require(t, shell[0])
			test(t, shell)
		})
	}
}

var trapSignals = []signal{{"HUP", syscall.SIGHUP}, {"INT", syscall.SIGINT}, {"TERM", syscall.SIGTERM}}

// A script with traps ends its check and then dies of the signal, so that a
// script that called it stops too.
func TestAScriptWithTrapsEndsByTheSignal(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		for _, style := range trapStyles {
			for _, p := range places {
				for _, s := range trapSignals {
					t.Run(style.name+", "+p.name+", "+s.name, func(t *testing.T) {
						t.Parallel()

						env, fake := p.env(t)

						// Outside Actions eval sets no trap.
						script := style.begin("$$") + ": >ready; sleep 20\n"
						argv := append(append([]string{}, shell...), "-c", script)
						proc, _ := ready(t, env, argv...)
						send(t, proc, true, s.sig)
						wantEndedBy(t, proc.Wait(), s.sig)

						if fake == nil {
							return
						}

						if run := onlyCheckRun(t, fake); run.Status != "completed" || run.Conclusion != "cancelled" {
							t.Errorf("check run = %+v, want cancelled", run)
						}
					})
				}
			}
		}
	})
}

// In a subshell $$ is the script around it, so its trap kills the subshell
// alone.
func TestASubshellWithTrapsEndsByTheSignalItself(t *testing.T) {
	t.Parallel()

	forEachShell(t, func(t *testing.T, shell []string) {
		t.Helper()

		for _, style := range trapStyles {
			for _, s := range trapSignals {
				t.Run(style.name+", "+s.name, func(t *testing.T) {
					t.Parallel()

					fake := spec.Fake(t)
					script := "(\n" + style.begin(ownPID) +
						"sh -c 'echo $PPID' >pid\n" + running + "\n)\necho \"subshell: $?\"\n"
					argv := append(append([]string{}, shell...), "-c", script)
					proc, dir := ready(t, spec.ActionsEnv(t, fake), argv...)

					signalPID(t, filepath.Join(dir, "pid"), s.sig)

					res := proc.Wait()
					want := fmt.Sprintf("subshell: %d\n", 128+int(s.sig))

					if res.TimedOut || res.ExitCode != 0 || !strings.Contains(res.Stdout+res.Stderr, want) {
						t.Errorf("result = %+v, want the script to carry on with %q", res, want)
					}
				})
			}
		}
	})
}

// signalPID signals the process the test's script wrote the id of to path.
func signalPID(t *testing.T, path string, sig syscall.Signal) {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		t.Fatal(err)
	}

	if err := syscall.Kill(pid, sig); err != nil {
		t.Fatal(err)
	}
}
