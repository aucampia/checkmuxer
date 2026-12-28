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

func TestAppCurrentOrgIsTheWorkingDirectorysOrganization(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Env["CHECKMUXER_SPEC_GH_REPO"] = spec.OrgRepo

	res := w.App(t, "install", "--current-org", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "orgs/"+spec.AppOrg+"/actions/")
	wantNoAppChanges(t, w)
}

func TestAppInstallWithTheOrganizationsSecretStopsOnWhatItCannotRead(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ target, value, path string }{
		{"--repo", spec.OrgRepo, "/orgs/" + spec.AppOrg + "/actions/variables/" + spec.VarID},
		{"--org", spec.AppOrg, "/orgs/" + spec.AppOrg + "/repos"},
		{"--org", spec.AppOrg, "/orgs/" + spec.AppOrg + "/actions/secrets/" + spec.SecretKey + "/repositories"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.OrgAppOrgStore(t)
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: tt.path, Times: 100, Status: http.StatusInternalServerError, Body: "broken read"})

			res := w.App(t, "install", tt.target, tt.value, "--apply", "--no-browser")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "broken read")

			if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); len(sec.Repos) != 0 {
				t.Errorf("the secret is visible to %v", sec.Repos)
			}
		})
	}
}

func TestAppTargetStopsWhenTheAccountCannotBeRead(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--current-org"}, {"--org", spec.AppOrg}} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.OrgAppOrgStore(t)
		w.Env["CHECKMUXER_SPEC_GH_REPO"] = spec.OrgRepo

		for _, path := range []string{"/users/" + spec.AppOrg, "/orgs/" + spec.AppOrg} {
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: path, Times: 100, Status: http.StatusInternalServerError, Body: "broken account"})
		}

		res := w.App(t, append([]string{"install", "--apply", "--no-browser"}, args...)...)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "broken account")
		wantNoAppChanges(t, w)
	}
}

func TestAppTargetCurrentRepoNeedsALoginForItsHost(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env["CHECKMUXER_SPEC_GH_REPO"] = spec.UserRepo
	w.Env["CHECKMUXER_SPEC_GH_HOSTS"] = "other.example"

	res := w.App(t, "install", "--current-repo", "--apply")
	wantExit(t, res, 1)
	wantNoAppChanges(t, w)
	wantContains(t, "stderr", res.Stderr, "gh auth login")
}

// orgFileApp records the organization's app with store file.
func orgFileApp(t *testing.T) (w *spec.AppWorld, keyFile string) {
	t.Helper()

	w = spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile = w.WriteKey(t, "org.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true}))
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	return w, keyFile
}

// A stored key GitHub can't check isn't said not to work, and one of a
// deleted app isn't either.
func TestAppStoredKeyThatCannotBeCheckedOrWhoseAppIsGone(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		spoil func(w *spec.AppWorld)
		want  string
	}{
		"unchecked": {func(w *spec.AppWorld) {
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/app", Times: 100, Status: http.StatusInternalServerError, Body: "no"})
		}, "can't check whether the key"},
		"gone": {func(w *spec.AppWorld) { w.Fake.DeleteApp(spec.OrgAppID) }, "is deleted on GitHub"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, _ := orgFileApp(t)
			tt.spoil(w)

			res := w.App(t, "install", "--org", spec.AppOrg, "--apply", "--no-browser")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want)
			wantLacks(t, "stderr", res.Stderr, "doesn't work as the app")
			wantNoAppChanges(t, w)
		})
	}
}

func TestAppUnreadableStoredKeyIsWarnedOf(t *testing.T) {
	t.Parallel()

	w, keyFile := orgFileApp(t)
	if err := os.WriteFile(keyFile, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "install", "--org", spec.AppOrg, "--key-source", "new", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "can't read the stored key")
	wantNoAppChanges(t, w)
}

func TestAppUninstallOfAnAppKeptByTheOrganizationHasNoKeyAtHand(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "uninstall", "--repo", spec.OrgRepo, "--no-browser")
	wantExit(t, res, 0)
	wantLacks(t, "stderr", res.Stderr, "stored key")
	wantContains(t, "stdout", res.Stdout, "would open the installation's settings")
	wantNoAppChanges(t, w)
}

// An interrupt while the key is on its way, for store org, leaves the key in
// a file and the organization untouched.
func TestAppCreateForAnOrganizationInterruptedKeepsTheKeyInAFile(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--apply")
	reg.World.Fake.Fail(githubfake.Failure{
		Method: http.MethodPost, PathPrefix: "/app-manifests/", Times: 1, Status: http.StatusForbidden,
		Header: map[string]string{"Retry-After": "3"}, Body: "You have exceeded a secondary rate limit.",
		OnFail: func() {
			if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
				t.Error(err)
			}
		},
	})

	res := reg.Finish(t)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "Finish putting the key in key store org")

	for _, r := range reg.World.Changes() {
		if !strings.HasPrefix(r.Path, "/app-manifests/") {
			t.Errorf("changed GitHub: %s %s", r.Method, r.Path)
		}
	}

	apps := reg.World.Record(t)
	if len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].Unfinished != "org" {
		t.Fatalf("record = %+v", apps)
	}

	if _, err := os.Stat(apps[0].KeyFile); err != nil {
		t.Error(err)
	}
}

func TestAppCreateSaysWhenTheFallbackKeyCannotBeRecorded(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--apply")
	// The key can still be written, below the data directory, but the record
	// in it can't be replaced.
	dir := reg.World.DataDir()
	if err := os.MkdirAll(filepath.Join(dir, "keys", spec.AppHost), 0o700); err != nil {
		t.Fatal(err)
	}

	reg.World.Fake.Fail(githubfake.Failure{
		Method: http.MethodPut, PathPrefix: "/orgs/" + spec.AppOrg + "/actions/secrets/", Times: 1, Status: http.StatusBadGateway, Body: "no",
		OnFail: func() {
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Error(err)
			}
		},
	})
	// So the directory can be removed.
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	res := reg.Finish(t)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "actions/secrets/"+spec.SecretKey+": 502", "permission denied")

	if _, err := os.Stat(filepath.Join(dir, "keys", spec.AppHost, spec.AppOrg+".private-key.pem")); err != nil {
		t.Errorf("the key isn't kept: %v", err)
	}
}

// Real GitHub refuses the reads before this one, but the fake ignores scopes.
func TestAppUninstallFromAnOrganizationsRepositoryWithoutAdminOrg(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

	res := w.App(t, "uninstall", "--repo", spec.OrgRepo, "--apply", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "didn't check whether "+spec.AppOrg+"'s secret or variables reach "+spec.OrgRepo)
	wantContains(t, "stderr", res.Stderr, "gh auth refresh --hostname "+spec.AppHost+" -s admin:org")
	wantLacks(t, "stdout", res.Stdout, "holds no credentials")

	// The steps are only named when one fails.
	w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodDelete, Path: "/repos/" + spec.OrgRepo + "/actions/secrets/" + spec.SecretKey,
		Times: 100, Status: http.StatusInternalServerError, Body: "broken delete",
	})

	res = w.App(t, "uninstall", "--repo", spec.OrgRepo, "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "holds no key of its own")
}
