package cli_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func wantNothingChanged(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	for _, r := range w.Changes() {
		t.Errorf("changed something: %s %s", r.Method, r.Path)
	}
}

func TestSetupStopsBeforeRegistering(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		args []string
		env  []string
		fail *githubfake.Failure
		// record is the App record to start from.
		record string
		want   []string
	}{
		"no working directory repository": {
			args: []string{"--current-repo"},
			want: []string{"finding the working directory's repository"},
		},
		"a working directory repository on another host": {
			args: []string{"--current-repo"},
			env:  []string{"CHECKMUXER_SPEC_GH_REPO", spec.UserRepo, "GITHUB_SERVER_URL", "https://elsewhere.example"},
			want: []string{"another host than " + spec.AppHost},
		},
		"another host": {
			env:  []string{"GITHUB_SERVER_URL", "https://elsewhere.example"},
			want: []string{"another host than " + spec.AppHost},
		},
		"an unreadable App record": {
			record: "apps: nope\n",
			want:   []string{"apps.yaml"},
		},
		"a repository that isn't there": {
			args: []string{"--repo", spec.AppUser + "/none"},
			want: []string{spec.AppUser + "/none doesn't exist"},
		},
		"the organization's secret, on the free plan, for a private repository": {
			args: []string{"--owner", spec.FreeOrg, "--repo", spec.FreeRepo, "--key-store", "org"},
			want: []string{"is on GitHub Free, where the organization's secret doesn't reach " + spec.FreeRepo},
		},
		"secrets that can't be listed": {
			args: []string{"--repo", spec.UserRepo},
			fail: &githubfake.Failure{Method: http.MethodGet, PathPrefix: "/repos/" + spec.UserRepo + "/actions/secrets", Status: http.StatusForbidden},
			want: []string{"403"},
		},
		"variables that can't be listed": {
			args: []string{"--repo", spec.UserRepo},
			env:  []string{"secret", "set"},
			fail: &githubfake.Failure{Method: http.MethodGet, PathPrefix: "/repos/" + spec.UserRepo + "/actions/variables", Status: http.StatusForbidden},
			want: []string{"403"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			if len(tt.env) > 0 && tt.env[0] == "secret" {
				w.SetRepoCreds(t, spec.UserRepo, 9, "other", "Iv23other", w.Keys[2])
			} else {
				w.Env = w.Env.With(tt.env...)
			}

			if tt.record != "" {
				w.WriteRecord(t, tt.record)
			}

			if tt.fail != nil {
				w.Fake.Fail(*tt.fail)
			}

			res := w.App(t, append([]string{"setup", "--apply", "--no-browser"}, tt.args...)...)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want...)
			wantLacks(t, "stderr", res.Stderr, "registration page")
			wantNothingChanged(t, w)
		})
	}
}

func TestSetupForAPublicRepositoryOfAFreeOrganizationTakesItsSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "setup", "--owner", spec.FreeOrg, "--repo", spec.FreeSite, "--key-store", "org")

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Would then install it on "+spec.FreeSite, "in "+spec.FreeOrg+"'s secret")
	wantNothingChanged(t, w)
}

func TestSetupWithoutARepositoryOnlyRegisters(t *testing.T) {
	t.Parallel()

	res := spec.NewAppWorld(t, spec.WorldOptions{}).App(t, "setup", "--key-store", "file")

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Would register the GitHub App", "Nothing was registered")
	wantLacks(t, "stdout", res.Stdout, "Would then install")

	w := spec.NewRegistrationWorld(t, spec.AppUser, "User")
	reg := w.StartRegistration(t, "setup", "--key-store", "file", "--apply")
	reg.Register(t)
	res = reg.Proc.Wait()

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "github app install")

	if apps := w.Record(t); len(apps) != 1 || apps[0].ID != spec.NewAppID {
		t.Errorf("record = %+v", apps)
	}
}

func TestSetupInterruptedWhileRegisteringRecordsNoApp(t *testing.T) {
	t.Parallel()

	w := spec.NewRegistrationWorld(t, spec.AppUser, "User")
	reg := w.StartRegistration(t, "setup", "--repo", spec.UserRepo, "--apply")

	if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	wantExit(t, reg.Proc.Wait(), 1)

	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestSetupRunAgainWithoutApplyChangesNothing(t *testing.T) {
	t.Parallel()

	for name, args := range map[string][]string{"with a repository": {"--repo", spec.UserRepo}, "without one": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			fallback := filepath.Join(t.TempDir(), "key.pem")

			if err := os.WriteFile(fallback, []byte(w.Keys[0].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			record := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true})
			record = strings.Replace(record, "    keys:\n", "    unfinished: file\n    keys:\n", 1)
			w.WriteRecord(t, record)

			res := w.App(t, append([]string{"setup"}, args...)...)

			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "Nothing was changed")

			if got := strings.Contains(res.Stdout, "Would then install it on "+spec.UserRepo); got != (args != nil) {
				t.Errorf("stdout = %s", res.Stdout)
			}

			wantNothingChanged(t, w)

			if data, err := os.ReadFile(w.RecordPath()); err != nil || string(data) != record {
				t.Errorf("record = %s, %v, want it as it was", data, err)
			}
		})
	}
}

// With no key store, an install that fails leaves the key only in memory,
// so setup says it is lost when it can't write it to a file either.
func TestSetupSaysTheKeyIsLostWhenItCantWriteItAfterAFailedInstall(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)

	w := spec.NewRegistrationWorld(t, spec.AppUser, "User")
	reg := w.StartRegistration(t, "setup", "--repo", spec.UserRepo, "--apply")
	reg.Register(t)
	reg.Proc.WaitForStdout(t, installMsg)

	if err := os.Chmod(w.DataDir(), 0o500); err != nil { //nolint:gosec // A directory, read-only.
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(w.DataDir(), 0o700); err != nil { //nolint:gosec // A directory again.
			t.Error(err)
		}
	})

	if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := reg.Proc.Wait()

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "so it is lost; generate a new one on ")
	wantLacks(t, "stderr", res.Stderr, "Finish the install with")
}
