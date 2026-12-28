package cli_test

import (
	"net/http"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

var waitingUntilDeleted = regexp.MustCompile(`Waiting until it is deleted`)

func startDelete(t *testing.T, w *spec.AppWorld) *spec.Process {
	t.Helper()

	opts := w.Options()
	opts.Timeout = time.Minute

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "delete", "--apply", "--no-browser")
	proc.WaitForStdout(t, waitingUntilDeleted)

	return proc
}

func appReads(w *spec.AppWorld) (n int) {
	for _, r := range w.Fake.Requests() {
		if r.Path == "/app" {
			n++
		}
	}

	return n
}

// wantKept checks that delete left the stored key and the app's record.
func wantKept(t *testing.T, w *spec.AppWorld, keyFile string) {
	t.Helper()

	if _, err := os.Stat(keyFile); err != nil {
		t.Error(err)
	}

	if apps := w.Record(t); len(apps) != 1 {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppDeleteDryRunWithAWorkingKeySaysItWouldWait(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)

	res := w.App(t, "delete", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Would delete the app", "would wait until it is deleted", "Nothing was changed")
	wantKept(t, w, keyFile)
}

func TestAppDeleteLooksAgainUntilTheAppIsGone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	proc := startDelete(t, w)

	// Once as it starts, then twice while it waits.
	for deadline := time.Now().Add(time.Minute); appReads(w) < 3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("looked %d times", appReads(w))
		}
	}

	w.Fake.DeleteApp(spec.UserAppID)

	res := proc.Wait()
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "is deleted")

	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}
}

func TestAppDeleteInterruptedWhileWaitingKeepsTheKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	proc := startDelete(t, w)

	if err := proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	wantExit(t, res, 1)
	wantKept(t, w, keyFile)
}

func TestAppDeleteKeepsAKeyGitHubStartsRefusingWhileWaiting(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/app", After: 1, Times: 100,
		Status: http.StatusUnauthorized, Body: "A JSON web token could not be decoded",
	})

	res := w.App(t, "delete", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "the stored key and the app's record are kept", "GitHub refused the key (401)")
	wantKept(t, w, keyFile)
}

func TestAppDeleteStopsOnWhatItCannotRead(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, w *spec.AppWorld)
		args  []string
		want  string
	}{
		{"a record that isn't YAML", func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.WriteRecord(t, "apps: [")
		}, nil, "apps.yaml"},
		{"no app recorded", func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.WriteRecord(t, "apps: []\n")
		}, nil, "the App record has no app on " + spec.AppHost},
		{"an owner with no app", nil, []string{"--owner", spec.AppOrg}, "has no app of " + spec.AppOrg},
		{"the repositories", func(_ *testing.T, w *spec.AppWorld) {
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/user/repos", Times: 100, Status: http.StatusInternalServerError, Body: "broken listing"})
		}, nil, "broken listing"},
		{"a holder's secret", func(_ *testing.T, w *spec.AppWorld) {
			w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
			w.Fake.Fail(githubfake.Failure{
				Method: http.MethodGet, Path: "/repos/" + spec.UserRepo + "/actions/secrets/" + spec.SecretKey,
				Times: 100, Status: http.StatusInternalServerError, Body: "broken secret",
			})
		}, []string{"--remove-credentials"}, "broken secret"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			keyFile := w.UserAppFileStore(t)

			if tt.setup != nil {
				tt.setup(t, w)
			}

			res := w.App(t, append([]string{"delete", "--apply", "--no-browser"}, tt.args...)...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want)
			wantNoAppChanges(t, w)

			if _, err := os.Stat(keyFile); err != nil {
				t.Error(err)
			}
		})
	}
}

// An app recorded with no client id is signed for with its id.
func TestAppDeleteSignsWithTheIDOfAnAppWithNoClientID(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, `""`, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true}))
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "delete", "--apply", "--no-browser")
	wantExit(t, res, 0)

	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppDeleteFindsHoldersWithTheSecretAlone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{spec.AppOrg, spec.OrgRepo, spec.OrgSite}}))
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})
	w.Fake.SetRepoSecret(spec.OrgSite, spec.SecretKey, w.Keys[1].KeyPEM)
	// Found both ways: by its variable and by the secret alone.
	w.Fake.SetRepoSecret(spec.OrgRepo, spec.SecretKey, w.Keys[1].KeyPEM)
	w.Fake.SetRepoVariable(spec.OrgRepo, spec.VarSlug, spec.OrgAppSlug)

	want := "still hold the app's credentials: " + spec.AppOrg + ", " + spec.OrgRepo + " and " + spec.OrgSite

	res := w.App(t, "delete", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, want)

	w.Fake.DeleteApp(spec.OrgAppID)

	res = w.App(t, "delete", "--remove-credentials", "--apply", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, want)

	if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); ok {
		t.Error("the organization's secret is still there")
	}

	for _, repo := range []string{spec.OrgRepo, spec.OrgSite} {
		if _, ok := w.Fake.RepoSecret(repo, spec.SecretKey); ok {
			t.Errorf("%s's secret is still there", repo)
		}
	}
}

func TestAppDeleteMatchesARecordedHolderWhateverItsCase(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{strings.ToUpper(spec.OrgSite)}}))
	w.Fake.SetRepoSecret(spec.OrgSite, spec.SecretKey, w.Keys[1].KeyPEM)
	// A variable that names no app.
	w.Fake.SetRepoVariable(spec.OrgSite, spec.VarID, "")
	w.Fake.DeleteApp(spec.OrgAppID)

	res := w.App(t, "delete", "--remove-credentials", "--apply", "--no-browser")
	wantExit(t, res, 0)

	if _, ok := w.Fake.RepoSecret(spec.OrgSite, spec.SecretKey); ok {
		t.Error("the secret is still there")
	}

	if vars := w.Fake.RepoVariables(spec.OrgSite); len(vars) != 0 {
		t.Errorf("variables still there: %v", vars)
	}
}

func TestAppDeleteReadsAHolderOnceWhateverCaseItIsRecordedIn(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		variables map[string]string
		// named is how the holder is spelled in the warning.
		named string
	}{
		{"the secret alone", nil, strings.ToUpper(spec.OrgSite)},
		{"variables", map[string]string{spec.VarSlug: spec.OrgAppSlug}, spec.OrgSite},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			recorded := strings.ToUpper(spec.OrgSite)
			w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", "",
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{recorded}}))
			w.Fake.SetRepoSecret(spec.OrgSite, spec.SecretKey, w.Keys[1].KeyPEM)

			for name, value := range tt.variables {
				w.Fake.SetRepoVariable(spec.OrgSite, name, value)
			}

			// A second read, under the record's spelling, would fail.
			w.Fake.Fail(githubfake.Failure{
				Method: http.MethodGet, Path: "/repos/" + recorded + "/actions/variables",
				Times: 100, Status: http.StatusInternalServerError, Body: "broken variables",
			})

			res := w.App(t, "delete", "--no-browser")
			wantExit(t, res, 0)
			wantContains(t, "stderr", res.Stderr, "still hold the app's credentials: "+tt.named)

			if strings.Contains(res.Stderr, "can't be read") {
				t.Errorf("stderr: %s", res.Stderr)
			}
		})
	}
}
