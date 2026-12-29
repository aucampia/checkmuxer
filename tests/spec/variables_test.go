package spec_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestColourComesFromTheOptionThenTheVariable(t *testing.T) {
	t.Parallel()

	// A warning, so there is something to colour.
	local := spec.LocalEnv(t).With("CHECKMUXER_DRY_RUN", badDryRun)

	for _, tt := range []struct {
		name   string
		env    spec.Env
		args   []string
		colour bool
	}{
		{"the variable", local.With("CHECKMUXER_COLOR", "always"), nil, true},
		{"the variable, over NO_COLOR", local.With("CHECKMUXER_COLOR", "always", "NO_COLOR", "1"), nil, true},
		{"the variable, with space around it", local.With("CHECKMUXER_COLOR", " always "), nil, true},
		{"a blank variable", local.With("CHECKMUXER_COLOR", "  "), nil, false},
		{"the option, over the variable", local.With("CHECKMUXER_COLOR", "always"), []string{"--color", "never"}, false},
		{"the option's default, over the variable", local.With("CHECKMUXER_COLOR", "always"), []string{"--color", "auto"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: tt.env}, append(tt.args, "run", "--name", "lint", "--", "true")...)
			if res.ExitCode != 0 || hasColour(res.Stderr) != tt.colour {
				t.Errorf("exit code = %d, stderr = %q, want colour: %v", res.ExitCode, res.Stderr, tt.colour)
			}
		})
	}
}

func TestABadColourVariableIsWarnedOfAndLeftOut(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_COLOR", "Always")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_COLOR") || hasColour(res.Stderr) {
		t.Errorf("exit code = %d, stderr = %q", res.ExitCode, res.Stderr)
	}
}

func TestHelpNamesTheVariables(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "run", "--help")
	if !strings.Contains(res.Stdout, "$CHECKMUXER_COLOR") {
		t.Errorf("stdout = %s", res.Stdout)
	}
}

func TestAVariableStandsInForItsOption(t *testing.T) {
	t.Parallel()

	sha := strings.Repeat("a", 40)

	for _, tt := range []struct {
		name string
		env  []string
		args []string
		want []string
		gone []string
	}{
		{
			name: "the fake's repository and sha",
			env:  []string{"CHECKMUXER_FAKE_REPO", "me/mine", "CHECKMUXER_FAKE_HEAD_SHA", sha, "CHECKMUXER_FAKE_NO_REPORT", "on"},
			want: []string{"GITHUB_REPOSITORY=me/mine\n", "CHECKMUXER_HEAD_SHA=" + sha + "\n"},
			gone: []string{"report: "},
		},
		{
			name: "the option over the variable",
			env:  []string{"CHECKMUXER_FAKE_REPO", "me/mine", "CHECKMUXER_FAKE_NO_REPORT", "1"},
			args: []string{"--repo", "me/theirs"},
			want: []string{"GITHUB_REPOSITORY=me/theirs\n"},
		},
		{
			name: "a false option over a true variable",
			env:  []string{"CHECKMUXER_FAKE_NO_REPORT", "1"},
			args: []string{"--no-report=off"},
			want: []string{"report: "},
		},
		{
			name: "a false variable",
			env:  []string{"CHECKMUXER_FAKE_NO_REPORT", "f"},
			want: []string{"report: "},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := spec.LocalEnv(t).With(tt.env...).With("TMPDIR", t.TempDir())
			args := append(append([]string{"github", "fake", "run"}, tt.args...), "--", "true")

			res := spec.Checkmuxer(t, spec.Options{Env: env}, args...)
			if res.ExitCode != 0 {
				t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
			}

			for _, w := range tt.want {
				if !strings.Contains(spec.Plain(res.Stderr), w) {
					t.Errorf("stderr lacks %q:\n%s", w, res.Stderr)
				}
			}

			for _, g := range tt.gone {
				if strings.Contains(spec.Plain(res.Stderr), g) {
					t.Errorf("stderr has %q:\n%s", g, res.Stderr)
				}
			}
		})
	}
}

func TestABadOrConflictingVariableIsAUsageError(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		env  []string
		args []string
		want []string
	}{
		{[]string{"CHECKMUXER_FAKE_QUIET", "2"}, []string{"github", "fake", "run", "--", "true"}, []string{"CHECKMUXER_FAKE_QUIET"}},
		{[]string{"CHECKMUXER_FAKE_ADDR", "nowhere"}, []string{"github", "fake", "run", "--", "true"}, []string{"CHECKMUXER_FAKE_ADDR"}},
		{[]string{"CHECKMUXER_APP_KEY_STORE", "none"}, []string{"github", "app", "create"}, []string{"CHECKMUXER_APP_KEY_STORE"}},
		{[]string{"CHECKMUXER_APP_KEY_SOURCE", "Auto"}, []string{"github", "app", "install", "--repo", "a/b"}, []string{"CHECKMUXER_APP_KEY_SOURCE"}},
		{
			[]string{"CHECKMUXER_APP_REPO", "a/b", "CHECKMUXER_APP_ORG", "o"},
			[]string{"github", "app", "uninstall"},
			[]string{"CHECKMUXER_APP_REPO", "CHECKMUXER_APP_ORG"},
		},
		{
			[]string{"CHECKMUXER_FAKE_REPORT", "r.md", "CHECKMUXER_FAKE_NO_REPORT", "1"},
			[]string{"github", "fake", "run", "--", "true"},
			[]string{"CHECKMUXER_FAKE_REPORT", "CHECKMUXER_FAKE_NO_REPORT"},
		},
	} {
		t.Run(strings.Join(tt.env, " "), func(t *testing.T) {
			t.Parallel()

			res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t).With(tt.env...)}, tt.args...)
			if res.ExitCode != 2 {
				t.Errorf("exit code = %d, want 2, stderr = %s", res.ExitCode, res.Stderr)
			}

			for _, w := range tt.want {
				if !strings.Contains(res.Stderr, w) {
					t.Errorf("stderr lacks %q:\n%s", w, res.Stderr)
				}
			}
		})
	}
}

func TestABadJobLogVariableIsWarnedOfAndLeftOut(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_JOB_LOG", "auto")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "lint")
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_JOB_LOG") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}
}

func TestTheJobLogVariableTakesBothValues(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"live", "at-end"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()

			env := spec.ActionsEnv(t, spec.Fake(t)).With("CHECKMUXER_JOB_LOG", value)

			res := spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "lint")
			wantExit(t, res, 0)
			wantLacks(t, "stderr", res.Stderr, "CHECKMUXER_JOB_LOG")
		})
	}
}

func TestYourOwnLoginAsOwnerMeansAPersonalApp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env = w.Env.With("CHECKMUXER_APP_KEY_STORE", "file")

	for _, args := range [][]string{
		{"create", "--owner", spec.AppUser},
		{"setup", "--owner", spec.AppUser},
	} {
		res := w.App(t, args...)
		wantExit(t, res, 0)
	}

	w.Env = w.Env.With("CHECKMUXER_APP_OWNER", strings.ToUpper(spec.AppUser))
	wantExit(t, w.App(t, "create"), 0)
}

func TestSuggestedCommandsCarryWhatAVariableCouldChange(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env = w.Env.With("CHECKMUXER_APP_OWNER", spec.AppUser, "CHECKMUXER_APP_KEY_STORE", "file")

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "github app create --owner "+spec.AppUser+" --key-store file --hostname ")
}

func TestBothAppIDVariablesMustNameOneApp(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		id   int64
		exit int
	}{
		{"the same app", spec.UserAppID, 0},
		{"different apps", spec.OrgAppID, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.UserAppFileStore(t)
			w.Env = w.Env.With("CHECKMUXER_APP_CLIENT_ID", spec.UserAppClientID, "CHECKMUXER_APP_ID", strconv.FormatInt(tt.id, 10))

			res := w.App(t, "install", "--repo", spec.UserRepo)
			wantExit(t, res, tt.exit)

			if tt.exit != 0 {
				wantContains(t, "stderr", res.Stderr, "CHECKMUXER_APP_ID")
				wantContains(t, "stderr", res.Stderr, "CHECKMUXER_APP_CLIENT_ID")
			}
		})
	}
}

func TestTheFakesCommandKeepsHowYouWantCheckmuxerToBehave(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With(
		"CHECKMUXER_COLOR", "never", "CHECKMUXER_SCOPE", "outer", "CHECKMUXER_APP_ID", "1",
		"CHECKMUXER_FAKE_QUIET", "1", "TMPDIR", t.TempDir())

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "github", "fake", "run", "--no-finalize", "--", "env")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "CHECKMUXER_COLOR=never\n")
	wantContains(t, "stdout", res.Stdout, "CHECKMUXER_APP_ID=1\n")
	wantLacks(t, "stdout", res.Stdout, "CHECKMUXER_SCOPE=outer")
	wantLacks(t, "stdout", res.Stdout, "CHECKMUXER_FAKE_QUIET")
}

// TestEveryOptionHasAVariableOrIsAnException holds the CLI to the "Options
// without a variable" section of docs/cli.md.
func TestEveryOptionHasAVariableOrIsAnException(t *testing.T) {
	t.Parallel()

	sections := spec.DocSections(t, cliDoc)
	excepted := map[string]bool{}

	for _, item := range section(t, sections, 2, "Options without a variable").Items {
		for _, term := range item.Terms {
			excepted[term] = true
		}
	}

	// variables is each option's variable within a group of commands.
	variables := map[string]string{}
	used := map[string]bool{}

	for _, cmd := range cliCommands(t) {
		if !cmd.leaf {
			continue
		}

		words := strings.Fields(cmd.path)
		group := ""

		if words[0] == "github" {
			group = strings.Join(words[:2], " ")
		}

		for _, f := range cmd.flags {
			name := f.forms[0]
			variable := strings.Join(f.envs, " ")

			var listed bool

			for _, term := range []string{name, cmd.path + " " + name, words[len(words)-1] + " " + name} {
				if excepted[term] {
					listed, used[term] = true, true
				}
			}

			if listed != (variable == "") {
				t.Errorf("%s %s: variable %q, listed as an exception: %v", cmd.path, name, variable, listed)
			}

			if listed {
				continue
			}

			if other, ok := variables[group+name]; ok && other != variable {
				t.Errorf("%s %s has %s, and %s on another command of the group", cmd.path, name, variable, other)
			}

			variables[group+name] = variable
		}
	}

	for term := range excepted {
		if strings.Contains(term, "--") && !used[term] {
			t.Errorf("%q is listed as an exception, and no command takes it", term)
		}
	}
}

func TestTheStateDirOptionIsPassedOn(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	work := t.TempDir()
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_STATE_DIR", "from-variable")

	res := spec.Checkmuxer(t, spec.Options{Env: env, Dir: work}, "run", "--state-dir", "state", "--", "sh", "-c", "echo $CHECKMUXER_STATE_DIR")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, filepath.Join(work, "state")+"\n")

	res = spec.Checkmuxer(t, spec.Options{Env: env, Dir: work}, "begin", "--state-dir", "state", "--fifo", "--eval", "lint")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "export CHECKMUXER_STATE_DIR="+"'"+filepath.Join(work, "state")+"'")

	res = spec.Checkmuxer(t, spec.Options{Env: env, Dir: work}, "finalize", "--state-dir", "state")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "lint")

	res = spec.Checkmuxer(t, spec.Options{Env: env, Dir: work}, "begin", "--fifo", "--eval", "other")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "export CHECKMUXER_STATE_DIR")

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env, Dir: work}, "end", "other", "0"), 0)
}

func TestTheNewKeyIsWaitedForInTheDownloadDir(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		args []string
		env  bool
	}{
		{"the option", []string{"--download-dir", "saved"}, false},
		{"the variable", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

			work := t.TempDir()
			dir := filepath.Join(work, "saved")

			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}

			if tt.env {
				w.Env = w.Env.With("CHECKMUXER_DOWNLOAD_DIR", dir)
			}

			opts := w.Options()
			opts.Dir = work

			args := append([]string{"github", "app", "install", "--repo", spec.UserRepo, "--key-source", "new", "--no-browser"}, tt.args...)
			res := spec.Checkmuxer(t, opts, args...)

			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "would wait for the key's download in "+dir+",")
		})
	}
}

func TestARelativeXDGPathIsIgnored(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	args := []string{"install", "--repo", spec.UserRepo, "--key-source", "new", "--no-browser"}
	home := w.Env["HOME"]

	w.Env = w.Env.With("XDG_DOWNLOAD_DIR", "relative")
	res := w.App(t, args...)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "download in "+filepath.Join(home, "Downloads")+",")

	w.Env = w.Env.With("HOME", "")
	res = w.App(t, args...)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--download-dir")
}

// A suggested command has to run as it is, whatever a variable says.
func TestSuggestedCommandsDoNotCarryWhatTheyRefuse(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env = w.Env.With("CHECKMUXER_APP_KEY_STORE", "none")

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "github app create --key-store keyring ")
}

func TestASuggestedInstallNamesItsAppOverTheAppIDVariables(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.SetOrgCreds(t)
	w.Env = w.Env.With("CHECKMUXER_APP_CLIENT_ID", spec.UserAppClientID)

	res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "install --org "+spec.AppOrg+" --client-id "+spec.OrgAppClientID)
}

func TestAppIDVariablesAreComparedAsNumbers(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Env = w.Env.With("CHECKMUXER_APP_CLIENT_ID", spec.UserAppClientID, "CHECKMUXER_APP_ID", "0"+strconv.FormatInt(spec.UserAppID, 10))

	wantExit(t, w.App(t, "install", "--repo", spec.UserRepo), 0)
}

func TestSuggestionsDropAStoreOrSourceThatCannotWork(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env = w.Env.With("CHECKMUXER_APP_KEY_STORE", "org")

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "github app create --key-store keyring ")

	w.Env = w.Env.With("CHECKMUXER_APP_OWNER", spec.OtherUser)
	res = w.App(t, "key", "list")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "from CHECKMUXER_APP_OWNER")
}

func TestAnEmptyDirectoryOptionIsRefused(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_STATE_DIR", "elsewhere")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--state-dir", "")
	wantExit(t, res, 2)
	wantContains(t, "stderr", res.Stderr, "--state-dir is empty")
}

func TestSuggestionsStandInForABadOrUnworkableVariable(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env = w.Env.With("CHECKMUXER_APP_KEY_STORE", "Keyring")

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "github app create --key-store keyring ")

	w = spec.NewAppWorld(t, spec.WorldOptions{})
	w.SetOrgCreds(t)
	w.Env = w.Env.With("CHECKMUXER_APP_KEY_SOURCE", "new")

	res = w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "install --org "+spec.AppOrg+" --key-source auto ")
}

func TestInstalledNamesTheVariableThatChoseAnOrganization(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_APP_ORG", "acme")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "github", "app", "install", "--installed")
	wantExit(t, res, 2)
	wantContains(t, "stderr", res.Stderr, "CHECKMUXER_APP_ORG")
}

func TestABadNamespaceOptionIsAUsageError(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"run", "--namespace", "a\nb", "--", "true"},
		{"run", "--namespace-separator", "a\tb", "--", "true"},
		{"finalize", "--namespace=a\rb"},
	} {
		fake := spec.Fake(t)
		res := spec.Checkmuxer(t, spec.Options{Env: spec.ActionsEnv(t, fake)}, args...)
		wantExit(t, res, 2)
		wantContains(t, "stderr", res.Stderr, "--namespace")
	}
}

func TestABadNamespaceVariableIsWarnedOfAndLeftOut(t *testing.T) {
	t.Parallel()

	for _, variable := range []string{"CHECKMUXER_NAMESPACE", "CHECKMUXER_NAMESPACE_SEPARATOR"} {
		fake := spec.Fake(t)
		env := spec.ActionsEnv(t, fake).With(variable, "a\nb")
		res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--name", "lint", "--", "true")
		wantExit(t, res, 0)
		wantContains(t, "stderr", res.Stderr, variable)
		wantCheckRuns(t, fake, "lint")
	}
}

func TestTheNamespaceOptionsArePassedOn(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_NAMESPACE_SEPARATOR", ":")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--namespace", "linux", "--name", "outer", "--",
		"checkmuxer", "run", "--name", "inner", "--", "true")
	wantExit(t, res, 0)
	wantCheckRuns(t, fake, "linux:inner", "linux:outer")

	res = spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "--fifo", "--eval", "--namespace", "linux", "lint")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "export CHECKMUXER_NAMESPACE='linux'\n")
	// What came from a variable is there already.
	wantLacks(t, "stdout", res.Stdout, "export CHECKMUXER_NAMESPACE_SEPARATOR")

	wantExit(t, spec.Checkmuxer(t, spec.Options{Env: env}, "finalize", "--namespace", "linux"), 0)
}

func TestTheFakesCommandDoesNotGetTheNamespace(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("CHECKMUXER_NAMESPACE", "outer", "CHECKMUXER_NAMESPACE_SEPARATOR", ":", "TMPDIR", t.TempDir())

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "github", "fake", "run", "--no-finalize", "--", "env")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "CHECKMUXER_NAMESPACE")
}

func TestASeparatorWithSpacesIsPassedOnIntact(t *testing.T) {
	t.Parallel()

	fake := spec.Fake(t)
	env := spec.ActionsEnv(t, fake)

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "run", "--namespace", "linux", "--namespace-separator", " / ",
		"--name", "outer", "--", "checkmuxer", "run", "--name", "inner", "--", "true")
	wantExit(t, res, 0)
	wantCheckRuns(t, fake, "linux / inner", "linux / outer")
}

func TestTheFakeFinalizesEveryNamespace(t *testing.T) {
	t.Parallel()

	env := spec.LocalEnv(t).With("TMPDIR", t.TempDir())

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "github", "fake", "run", "--no-report", "--",
		"sh", "-c", "checkmuxer begin lint && checkmuxer begin --namespace linux lint")
	wantExit(t, res, 0)

	for _, name := range []string{`"lint"`, `"linux/lint"`} {
		wantContains(t, "stderr", res.Stderr, name+": completed cancelled")
	}
}

func TestBeginEvalPassesTheNamespaceOnWhenItCantReport(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "begin", "--fifo", "--eval", "--namespace", "linux", "lint")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "export CHECKMUXER_NAMESPACE='linux'\n")
}
