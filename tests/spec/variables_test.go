package spec_test

import (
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
	env := spec.ActionsEnv(t, fake).With("CHECKMUXER_JOB_LOG", "live")

	res := spec.Checkmuxer(t, spec.Options{Env: env}, "begin", "lint")
	if res.ExitCode != 0 || !strings.Contains(res.Stderr, "CHECKMUXER_JOB_LOG") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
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
