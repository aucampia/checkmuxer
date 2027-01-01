package spec_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// execEnvs are the places where run becomes its command.
func execEnvs(t *testing.T) map[string]spec.Env {
	t.Helper()

	return map[string]spec.Env{
		"outside GitHub Actions":   spec.LocalEnv(t),
		"a job with reporting off": spec.ActionsEnv(t, spec.Fake(t)).With("CHECKMUXER_REPORT", "false"),
	}
}

// probe lists which file descriptors of 0 to 9 are open, into the file seen.
const probe = `for fd in 0 1 2 3 4 5 6 7 8 9; do (eval ": <&$fd") 2>/dev/null && echo $fd; done >seen; exit 0`

func TestRunThatDoesntReportIsAsTheBareCommand(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		before  string
		command []string
	}{
		"output and exit code":   {"", []string{"sh", "-c", "echo out; echo err >&2; exit 4"}},
		"SIGTERM":                {"", []string{"sh", "-c", "kill -TERM $$; echo alive"}},
		"SIGINT":                 {"", []string{"sh", "-c", "kill -INT $$; echo alive"}},
		"SIGQUIT":                {"ulimit -c 0;", []string{"sh", "-c", "kill -QUIT $$; echo alive"}},
		"SIGUSR1":                {"", []string{"sh", "-c", "kill -USR1 $$; echo alive"}},
		"SIGPIPE":                {"", []string{"sh", "-c", "kill -PIPE $$; echo alive"}},
		"SIGKILL":                {"", []string{"sh", "-c", "kill -KILL $$; echo alive"}},
		"ignored SIGINT, SIGHUP": {"trap '' INT HUP;", []string{"sh", "-c", "kill -INT $$; kill -HUP $$; echo alive"}},
		"closed stdin":           {"exec <&-;", []string{"sh", "-c", probe}},
		"closed stdout":          {"exec >&-;", []string{"sh", "-c", probe}},
		"inherited descriptors":  {"exec 3</dev/null 7</dev/null;", []string{"sh", "-c", probe}},
		"descriptor limit":       {"ulimit -S -n 77;", []string{"sh", "-c", "ulimit -S -n"}},
	}

	for name, c := range cases {
		for where, env := range execEnvs(t) {
			t.Run(name+"/"+where, func(t *testing.T) {
				t.Parallel()

				dir := t.TempDir()
				seen := func() string {
					b, _ := os.ReadFile(filepath.Join(dir, "seen")) //nolint:errcheck // Not every case writes it.

					return string(b)
				}

				run := func(prefix ...string) (spec.Result, string) {
					argv := append([]string{"sh", "-c", c.before + ` exec "$@"`, "sh"}, append(prefix, c.command...)...)

					return spec.Run(t, spec.Options{Env: env, Dir: dir}, argv...), seen()
				}

				bare, seenBare := run()
				got, seenGot := run("checkmuxer", "run", "--")

				if got != bare || seenGot != seenBare {
					t.Errorf("got %+v with %q, want %+v with %q", got, seenGot, bare, seenBare)
				}
			})
		}
	}
}

func TestRunThatDoesntReportBecomesTheCommand(t *testing.T) {
	t.Parallel()

	for where, env := range execEnvs(t) {
		t.Run(where, func(t *testing.T) {
			t.Parallel()

			res := spec.Shell(t, spec.Options{Env: env}, `echo $$; exec checkmuxer run -- sh -c 'echo $$'`)

			pids := strings.Fields(res.Stdout)
			if res.ExitCode != 0 || len(pids) != 2 || pids[0] != pids[1] || res.Stderr != "" {
				t.Errorf("result = %+v, want the command in the process of run", res)
			}
		})
	}
}

func TestRunWithSomethingLeftToDoStays(t *testing.T) {
	t.Parallel()

	job := func() spec.Env { return spec.ActionsEnv(t, spec.Fake(t)).With("GITHUB_TOKEN", "") }

	for name, c := range map[string]struct {
		env     spec.Env
		options string
	}{
		"--verbose":                  {spec.LocalEnv(t), "--verbose"},
		"--findings-format":          {spec.LocalEnv(t), "--findings-format sarif --findings-file report.sarif"},
		"a job that warns of itself": {job(), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := spec.Shell(t, spec.Options{Env: c.env, Dir: t.TempDir()},
				`echo '`+cleanSARIF+`' >report.sarif; touch -t 203001010000 report.sarif; echo $$; checkmuxer run `+
					c.options+` -- sh -c 'echo $PPID'; true`)

			pids := strings.Fields(res.Stdout)
			if res.ExitCode != 0 || len(pids) != 2 || pids[0] == pids[1] {
				t.Errorf("result = %+v, want the command in a process of its own", res)
			}
		})
	}
}

func TestRunThatBecomesTheCommandGivesItTheSameEnvironment(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_NAME", "lint", "KEPT", "value")
	bare := spec.Run(t, spec.Options{Env: env}, "env")
	got := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--", "env")

	lines := func(s string) []string {
		all := strings.Split(strings.TrimSpace(s), "\n")
		slices.Sort(all)

		// The variables of the check go to no command of run, and the
		// others are of the coverage of the checkmuxer the tests build.
		return slices.DeleteFunc(all, func(l string) bool {
			return strings.HasPrefix(l, "CHECKMUXER_NAME=") || strings.HasPrefix(l, "TMPDIR=") ||
				strings.HasPrefix(l, "HOME=") || strings.HasPrefix(l, "GOCOVERDIR=") ||
				strings.HasPrefix(l, "CHECKMUXER_SPEC_COVER_PID=")
		})
	}

	if !slices.Equal(lines(bare.Stdout), lines(got.Stdout)) || strings.Contains(got.Stdout, "CHECKMUXER_NAME=") {
		t.Errorf("environment = %q, want that of the bare command, %q, without CHECKMUXER_NAME", got.Stdout, bare.Stdout)
	}
}

func TestRunThatBecomesTheCommandPassesItsOptionsOn(t *testing.T) {
	t.Parallel()

	env := spec.ActionsEnv(t, spec.Fake(t))
	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--no-report", "--",
		"sh", "-c", `echo "$CHECKMUXER_REPORT"`)

	if res.ExitCode != 0 || res.Stdout != "false\n" || res.Stderr != "" {
		t.Errorf("result = %+v, want the command to have CHECKMUXER_REPORT=false", res)
	}
}

func TestRunThatBecomesTheCommandSaysWhyItCantStartIt(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for name, mode := range map[string]os.FileMode{"notexecutable": 0o600, "binary": 0o700} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("\x00\x01\x02"), mode); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "nohashbang"), []byte("echo \"$0 $1\"; exit 3\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	for command, want := range map[string]int{
		"checkmuxer-no-such-command": 127, "./missing": 127, "./notexecutable": 126, "./binary": 126,
	} {
		res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t), Dir: dir}, "run", "--", command)
		if res.ExitCode != want || res.Signal != syscall.Signal(0) || res.Stdout != "" ||
			!strings.HasPrefix(res.Stderr, "checkmuxer: ") || strings.Count(res.Stderr, "\n") != 1 {
			t.Errorf("%s: result = %+v, want exit code %d and one line saying why", command, res, want)
		}
	}

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t), Dir: dir}, "run", "--", "./nohashbang", "arg")
	if res.ExitCode != 3 || res.Stdout != "./nohashbang arg\n" || res.Stderr != "" {
		t.Errorf("result = %+v, want the script run by /bin/sh", res)
	}
}
