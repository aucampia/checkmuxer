package spec_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func rateLimit(method, path string) githubfake.Failure {
	return githubfake.Failure{Method: method, Path: path, Times: 1, Status: http.StatusForbidden,
		Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour}
}

// tooManyRequests is a 429 with no rate limit headers, and a message that
// doesn't say rate limit.
func tooManyRequests(method, path string) githubfake.Failure {
	return githubfake.Failure{Method: method, Path: path, Times: 1, Status: http.StatusTooManyRequests, Body: "Too Many Requests"}
}

func TestGitHubAppStopsOnARateLimitWhereverItHitsOne(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		world func(t *testing.T, w *spec.AppWorld)
		fail  githubfake.Failure
		args  []string
	}{
		{
			name:  "reading an organization's plan for a repository",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
			fail:  rateLimit(http.MethodGet, "/orgs/acme"),
			args:  []string{"install", "--repo", spec.OrgRepo},
		},
		{
			name:  "reading an organization's plan for setup",
			world: func(*testing.T, *spec.AppWorld) {},
			fail:  rateLimit(http.MethodGet, "/orgs/acme"),
			args:  []string{"setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--key-store", "org"},
		},
		{
			name:  "reading an organization's plan for create",
			world: func(*testing.T, *spec.AppWorld) {},
			fail:  rateLimit(http.MethodGet, "/orgs/acme"),
			args:  []string{"create", "--owner", spec.AppOrg, "--key-store", "org"},
		},
		{
			name:  "reading whether an organization holds the secret",
			world: func(_ *testing.T, w *spec.AppWorld) { w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all") },
			fail:  rateLimit(http.MethodGet, "/orgs/acme/actions/secrets/"+spec.SecretKey),
			args:  []string{"install", "--repo", spec.OrgRepo},
		},
		{
			name:  "listing an organization's installations for a repository",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
			fail:  rateLimit(http.MethodGet, "/orgs/acme/installations"),
			args:  []string{"install", "--repo", spec.OrgRepo},
		},
		{
			name:  "listing an organization's installations for the organization",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
			fail:  rateLimit(http.MethodGet, "/orgs/acme/installations"),
			args:  []string{"install", "--org", spec.AppOrg},
		},
		{
			name:  "asking as the app whether it is installed in the organization",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); orgAppFileStore(t, w) },
			fail:  rateLimit(http.MethodGet, "/orgs/acme/installation"),
			args:  []string{"install", "--org", spec.AppOrg},
		},
		{
			name: "listing a Free organization's repositories",
			world: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				w.WriteRecord(t, spec.AppRecord(spec.FreeOrg, "organization", 44, "checkmuxer-freeco", "Iv23free", "org", ""))
				w.Fake.SetOrgSecret(spec.FreeOrg, spec.SecretKey, orgItem("selected"))
			},
			fail: rateLimit(http.MethodGet, "/orgs/freeco/repos"),
			args: []string{"install", "--org", spec.FreeOrg},
		},
		{
			name:  "reading an organization's variables for the key's holders",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
			fail:  rateLimit(http.MethodGet, "/orgs/acme/actions/variables"),
			args:  []string{"key", "list"},
		},
		// A 429 is a rate limit whatever its message says.
		{
			name:  "a 429 through gh",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
			fail:  tooManyRequests(http.MethodGet, "/orgs/acme/actions/variables"),
			args:  []string{"key", "list"},
		},
		{
			name:  "a 429 asking as the app",
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); orgAppFileStore(t, w) },
			fail:  tooManyRequests(http.MethodGet, "/orgs/acme/installation"),
			args:  []string{"install", "--org", spec.AppOrg},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			tt.world(t, w)
			w.Fake.Fail(tt.fail)

			// B23: a rate limit stops the command at once, with no call to
			// GitHub after it.
			res := w.App(t, tt.args...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "rate limit")
			wantNoChanges(t, w)
			wantLastRequest(t, w, tt.fail)
		})
	}
}

// wantLastRequest checks that the request fail answered, the first that
// matched it, is the last GitHub got, so nothing was asked of it after, not
// even the same call again.
func wantLastRequest(t *testing.T, w *spec.AppWorld, fail githubfake.Failure) {
	t.Helper()

	reqs := w.Fake.Requests()

	failed := slices.IndexFunc(reqs, func(r githubfake.Request) bool { return r.Method == fail.Method && r.Path == fail.Path })
	if failed < 0 {
		t.Fatalf("GitHub got no %s %s", fail.Method, fail.Path)
	}

	for _, r := range reqs[failed+1:] {
		t.Errorf("GitHub got %s %s after the rate limit", r.Method, r.Path)
	}
}

func TestGitHubAppUninstallForAWholeOrganizationLeavesTheRecordOnARateLimit(t *testing.T) {
	t.Parallel()

	// The organization holds the secret alone, with no variable naming its
	// key, so only the record says which key it held.
	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "org", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{spec.AppOrg}}))
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected"})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Fake.Fail(rateLimit(http.MethodGet, "/repos/acme/api/actions/variables"))

	before := readFile(t, w.RecordPath())

	res := w.App(t, "uninstall", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "rate limit")

	// The scan is read before anything changes, so the rate limit leaves the
	// organization's credentials, and the record, as they were.
	wantNoChanges(t, w)

	if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok {
		t.Error("the organization's secret is gone")
	}

	if after := readFile(t, w.RecordPath()); after != before {
		t.Errorf("record changed:\n%s\nwas:\n%s", after, before)
	}
}

func TestGitHubAppStopsWhenItCantListTheOrganizationsInstallationsToUninstall(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--repo", spec.OrgRepo}, {"--org", spec.AppOrg}} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.OrgAppOrgStore(t)
		w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
		w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/orgs/acme/installations", Times: 100, Status: http.StatusInternalServerError})

		res := w.App(t, append([]string{"uninstall", "--apply"}, args...)...)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "listing acme's installations")

		if len(w.Fake.Installations()) != 1 {
			t.Errorf("%v: uninstalled the app", args)
		}
	}
}

func TestGitHubAppInstallGoesOnWhenItCantListTheOrganizationsInstallations(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/orgs/acme/installations", Times: 100, Status: http.StatusInternalServerError})

	// Not known to be installed, so it asks for the install page.
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "from a terminal", "Stopped before changing anything")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallCompletesTheAppFromTheOldClientIDVariableWithTheKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	w.Fake.SetRepoVariable(spec.UserRepo, spec.VarClientID, spec.UserAppClientID)

	// The old setup's variable names the app by client id alone; the key
	// signs GET /app, which gives the rest.
	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", w.WriteKey(t, "key.pem", w.Keys[0]), "--apply")
	wantExit(t, res, 0)
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	if apps := w.Record(t); len(apps) != 1 || apps[0].ID != spec.UserAppID || apps[0].Slug != spec.UserAppSlug {
		t.Errorf("record = %+v", apps)
	}

	// A key that isn't the app's can't complete it.
	other := spec.NewAppWorld(t, spec.WorldOptions{})
	other.Fake.SetRepoVariable(spec.UserRepo, spec.VarClientID, spec.UserAppClientID)

	res = other.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", other.WriteKey(t, "other.pem", other.Keys[1]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "isn't the app "+spec.UserAppClientID+"'s")
	wantNoChanges(t, other)
}

func TestGitHubAppInstallForAWholeOrganizationWarnsOfAnInstallationOnSelectedRepositories(t *testing.T) {
	t.Parallel()

	for _, world := range []func(t *testing.T, w *spec.AppWorld){
		func(t *testing.T, w *spec.AppWorld) { t.Helper(); orgAppFileStore(t, w) },
		func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.OrgAppOrgStore(t) },
	} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		world(t, w)
		w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)

		res := w.App(t, "install", "--org", spec.AppOrg)
		wantExit(t, res, 0)
		wantContains(t, "stderr", res.Stderr, "the installation is on selected repositories only", "change it to all repositories on "+spec.AppServer)
	}
}

func TestGitHubAppInstallForAWholeOrganizationRefusesASecretItCantWiden(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "private"})

	res := w.App(t, "install", "--org", spec.AppOrg, "--key-source", "org", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "acme's secret is visible to private repositories", "--import-key-file or --key-source new")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallRefusesAnOrganizationsVariableItCantSelectTheRepositoryIn(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})

	for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
		vis := "all"
		if name == spec.VarFingerprint {
			vis = "private"
		}

		w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: vis})
	}

	w.SetRepoCreds(t, spec.OrgSite, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

	// OrgSite is public, so a variable visible to private repositories
	// leaves it out, and only a selected one takes a list. The refusal keeps
	// the repository's own credentials, which --force would swap.
	res := w.App(t, "install", "--repo", spec.OrgSite, "--key-source", "org", "--force", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "acme's variable "+spec.VarFingerprint+" is visible to private repositories, which leaves out "+spec.OrgSite)
	wantNoChanges(t, w)
}

func TestGitHubAppInstallWithForceSwapsTheRepositorysOwnCredentialsForTheOrganizations(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "org", "--force", "--apply")
	wantExit(t, res, 0)

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !slices.Equal(sec.Repos, []int64{201}) {
		t.Errorf("the secret is visible to %v", sec.Repos)
	}

	wantNoRepoCreds(t, w, spec.OrgRepo)
}

func TestGitHubAppUninstallTakesBothTheRepositorysOwnAndTheOrganizationsCredentials(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	if res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply"); res.ExitCode != 0 {
		t.Fatalf("install: %s", res.Stderr)
	}

	w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

	res := w.App(t, "uninstall", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)
	wantNoRepoCreds(t, w, spec.OrgRepo)

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); len(sec.Repos) != 0 {
		t.Errorf("the secret is visible to %v", sec.Repos)
	}
}

func TestGitHubAppUninstallSaysWhenTheRepositoryHoldsNoCredentials(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		repo  string
		world func(t *testing.T, w *spec.AppWorld)
	}{
		{spec.UserRepo, func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.UserAppFileStore(t)
			w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
		}},
		{spec.OrgRepo, func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.OrgAppOrgStore(t)
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
		}},
	} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		tt.world(t, w)

		res := w.App(t, "uninstall", "--repo", tt.repo, "--apply")
		wantExit(t, res, 0)
		wantContains(t, "stdout", res.Stdout, tt.repo+" holds no credentials of the app")
	}
}

func userKeyHeldByTools(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Holders: []string{spec.UserRepo}}))
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
}

func TestGitHubAppKeyRotateKeepsTheNewKeyWhenNoHolderTakesIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userKeyHeldByTools(t, w)
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/tools/actions/secrets/" + spec.SecretKey, Times: 1,
		Status: http.StatusInternalServerError})

	newKey := w.WriteKey(t, "new.pem", w.Keys[2])

	res := w.App(t, "key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[0]), "--import-key-file", newKey, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "octo-user/tools keeps the old key", "no holder took the new key", "kept in "+newKey)

	if _, err := os.Stat(newKey); err != nil {
		t.Errorf("the new key's file is gone: %v", err)
	}

	if got, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); got != w.Keys[0].KeyPEM {
		t.Error("the repository's secret changed")
	}
}

func TestGitHubAppKeyRotateCountsAHolderWhoseSecretTookTheNewKey(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		fail githubfake.Failure
		code int
	}{
		{"failure", githubfake.Failure{Method: http.MethodPatch, Path: "/repos/octo-user/tools/actions/variables/" + spec.VarFingerprint, Times: 1,
			Status: http.StatusInternalServerError}, 1},
		{"rate limit", rateLimit(http.MethodPatch, "/repos/octo-user/tools/actions/variables/"+spec.VarFingerprint), 1},
	} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		userKeyHeldByTools(t, w)
		w.Fake.Fail(tt.fail)

		fp2 := spec.Fingerprint(t, w.Keys[2])

		newKey := w.WriteKey(t, "new.pem", w.Keys[2])

		res := w.App(t, "key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[0]), "--import-key-file", newKey, "--apply")
		wantExit(t, res, tt.code)
		wantContains(t, "stderr", res.Stderr, "octo-user/tools's secret holds the new key "+fp2, "set it to "+fp2)

		wantContains(t, "stderr", res.Stderr, "keep the new key's file")

		// The holder's variable still names the old key, so the new key's
		// file stays until it is set.
		if _, err := os.Stat(newKey); err != nil {
			t.Errorf("%s: the new key's file is gone: %v", tt.name, err)
		}

		if got, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); got != w.Keys[2].KeyPEM {
			t.Errorf("%s: the repository's secret isn't the new key", tt.name)
		}

		// Nothing is recorded after a rate limit.
		if tt.name == "rate limit" {
			continue
		}

		held := false

		for _, k := range w.Record(t)[0].Keys {
			held = held || (k.Fingerprint == fp2 && slices.Equal(k.Holders, []string{spec.UserRepo}))
		}

		if !held {
			t.Errorf("record = %+v", w.Record(t))
		}
	}
}

func TestGitHubAppCreateServesItsPageWhileTheBrowserRuns(t *testing.T) {
	t.Parallel()

	// A browser that stays open, as most do when BROWSER starts one.
	browser := "/bin/sh -c 'exec sleep 10 </dev/null >/dev/null 2>&1'"
	start := time.Now()
	reg := spec.StartRegistrationWithBrowser(t, browser, spec.AppUser, "User", "create", "--key-store", "file", "--apply")
	res := reg.Finish(t)
	wantExit(t, res, 0)

	// The page answers, and it ends a moment after it is done, leaving the
	// browser open.
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("waited %v for the browser", took)
	}
}

func TestGitHubAppInstallRestoresARepositorysMissingIdentityVariables(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[2].KeyPEM)
	w.Fake.SetRepoVariable(spec.UserRepo, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[2]))

	// The repository keeps its own key, and gets the variables that name the
	// app, which workflows need to use it.
	res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "set up already")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
}

func TestGitHubAppInstallRecordsTheAppItFindsOnARepositorySetUpAlready(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

	// No App record: the repository's variables name the app, which is
	// installed on it already, and it is recorded.
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "set up already")

	if apps := w.Record(t); len(apps) != 1 || apps[0].Slug != spec.OrgAppSlug {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallRefusesAnAppOfAnotherOwnerNamedByFlag(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	opts := w.Options()
	opts.Timeout = installTimeout

	// The flag names acme's app for octo-user's repository, and the browser
	// downloads a new key of acme's app.
	proc := spec.StartCheckmuxer(t, opts, "github", "app", "install", "--repo", spec.UserRepo,
		"--client-id", spec.OrgAppClientID, "--key-source", "new", "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting for the key's download"))

	download := filepath.Join(w.Downloads(), spec.OrgAppSlug+".2026-12-19.private-key.pem")
	if err := os.WriteFile(download, []byte(w.Keys[1].KeyPEM), 0o644); err != nil { //nolint:gosec // As the browser writes it.
		t.Fatal(err)
	}

	res := proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "belongs to acme, not octo-user")
	wantNoChanges(t, w)

	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallRefusesAStoredKeyGitHubRejects(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)

	// The stored key isn't one of the app's on GitHub, say since it was
	// deleted there.
	if err := os.WriteFile(keyFile, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "record", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "would go in octo-user/tools's secret, doesn't work as the app")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallWithTheOrganizationsSecretDeletesTheRepositorysLeftoverVariables(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// Variables of the repository's own, without its secret, would win over
	// the organization's.
	w.Fake.SetRepoVariable(spec.OrgRepo, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[0]))

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "org", "--force", "--apply")
	wantExit(t, res, 0)
	wantNoRepoCreds(t, w, spec.OrgRepo)
}

func TestGitHubAppInstallRestoresTheOrganizationsMissingIdentityVariables(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		args []string
		want func(t *testing.T, v githubfake.OrgItem)
	}{
		{[]string{"--repo", spec.OrgRepo}, func(t *testing.T, v githubfake.OrgItem) {
			t.Helper()

			if !slices.Equal(v.Repos, []int64{201}) {
				t.Errorf("visible to %v", v.Repos)
			}
		}},
		{[]string{"--org", spec.AppOrg}, func(t *testing.T, v githubfake.OrgItem) {
			t.Helper()

			if v.Visibility != "all" {
				t.Errorf("visibility = %s", v.Visibility)
			}
		}},
	} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "org", "",
			spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{spec.AppOrg}}))
		w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

		// The organization's credentials lack the client id variable.
		w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected"})

		for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
			if name != spec.VarClientID {
				w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "selected"})
			}
		}

		res := w.App(t, append([]string{"install", "--apply"}, tt.args...)...)
		wantExit(t, res, 0)

		v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarClientID)
		if !ok || v.Value != spec.OrgAppClientID {
			t.Fatalf("%v: client id variable = %+v, %v", tt.args, v, ok)
		}

		tt.want(t, v)
	}
}

func TestGitHubAppLeavesAnotherAppsCredentialsAlone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	// UserSite holds another app's credentials.
	w.SetRepoCreds(t, spec.UserSite, 99, "other-app", "Iv23other", w.Keys[3])
	fp3 := spec.Fingerprint(t, w.Keys[3])

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, fp3, spec.UserSite)

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == fp3 {
			t.Errorf("recorded the other app's key: %+v", k)
		}
	}

	w.Fake.DeleteApp(spec.UserAppID)

	res = w.App(t, "delete", "--remove-credentials", "--apply")
	wantExit(t, res, 0)

	if got, _ := w.Fake.RepoSecret(spec.UserSite, spec.SecretKey); got != w.Keys[3].KeyPEM {
		t.Error("deleted the other app's secret")
	}
}

func TestGitHubAppReadsARecordedHolderTheRepositoryListingLeavesOut(t *testing.T) {
	t.Parallel()

	hidden := spec.AppUser + "/hidden"
	gone := spec.AppUser + "/gone"

	w := spec.NewAppWorld(t, spec.WorldOptions{ExtraRepos: []githubfake.Repo{{Name: "hidden", ID: 103, Visibility: "private", Unlisted: true}}})
	w.UserAppFileStore(t, hidden, gone)
	w.SetRepoCreds(t, hidden, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, hidden)
	wantLacks(t, "stdout", res.Stdout, gone)

	held := false
	for _, k := range w.Record(t)[0].Keys {
		held = held || slices.Equal(k.Holders, []string{hidden})
	}

	if !held {
		t.Errorf("record = %+v", w.Record(t))
	}
}

// B11: GitHub answers 404 for a deleted repository and for a private one the
// token can't see, so a recorded holder's 404 counts as gone only when the
// token can see every repository of the owner.
func TestGitHubAppTakesARecordedHolders404AsGoneOnlyWhenTheTokenSeesEveryRepository(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, owner, scopes string
		member, gone        bool
		// refused fails the read of gh's membership, which the output says.
		refused bool
		// forbidden refuses it for good, so another token is the way out.
		forbidden bool
	}{
		{name: "the user's own, classic repo token", owner: spec.AppUser, scopes: "repo", gone: true},
		{name: "the user's own, fine-grained token", owner: spec.AppUser},
		{name: "the user's own, public_repo token", owner: spec.AppUser, scopes: "public_repo"},
		{name: "an organization's, owner", owner: spec.AppOrg, scopes: "admin:org, repo", gone: true},
		{name: "an organization's, member", owner: spec.AppOrg, scopes: "admin:org, repo", member: true},
		{name: "an organization's, fine-grained token", owner: spec.AppOrg},
		{name: "an organization's, membership unreadable", owner: spec.AppOrg, scopes: "admin:org, repo", refused: true},
		{name: "an organization's, membership forbidden", owner: spec.AppOrg, scopes: "admin:org, repo", forbidden: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			holder := tt.owner + "/gone"
			w := spec.NewAppWorld(t, spec.WorldOptions{OrgMember: tt.member})
			w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = tt.scopes

			if tt.owner == spec.AppOrg {
				w.OrgAppOrgStore(t)
				w.RecordHolder(t, w.Keys[1], holder)
			} else {
				w.UserAppFileStore(t, holder)
			}

			if tt.refused {
				w.Fake.Fail(githubfake.Failure{PathPrefix: "/user/memberships/", Times: 1, Status: http.StatusInternalServerError, Body: "boom"})
			}

			if tt.forbidden {
				w.Fake.Fail(githubfake.Failure{PathPrefix: "/user/memberships/", Times: 1, Status: http.StatusForbidden, Body: "no"})
			}

			res := w.App(t, "key", "list")
			wantExit(t, res, 0)

			if tt.refused {
				wantContains(t, "stderr", res.Stderr, "couldn't be checked, so run this again", "boom")
				wantLacks(t, "stderr", res.Stderr, "a classic token")
			}

			recorded := false
			for _, k := range w.Record(t)[0].Keys {
				recorded = recorded || slices.Contains(k.Holders, holder)
			}

			if recorded == tt.gone {
				t.Errorf("recorded as a holder = %v, want %v\n%s%s", recorded, !tt.gone, res.Stdout, res.Stderr)
			}

			if !tt.gone {
				wantContains(t, "stderr", res.Stderr, "can't read", holder, "a private repository the token can't see")
			}

			if !tt.gone && !tt.refused {
				wantContains(t, "stderr", res.Stderr, "a classic token with the repo scope")
			}
		})
	}
}

func TestGitHubAppLeavesAloneAHolderThatNamesAnotherAppBySlugAlone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	// UserSite holds another app's key, naming it by slug only.
	w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[3].KeyPEM)
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarSlug, "other-app")
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[3]))
	fp3 := spec.Fingerprint(t, w.Keys[3])

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, fp3, spec.UserSite)

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == fp3 {
			t.Errorf("recorded the other app's key: %+v", k)
		}
	}

	w.Fake.DeleteApp(spec.UserAppID)

	res = w.App(t, "delete", "--remove-credentials", "--apply")
	wantExit(t, res, 0)

	if got, _ := w.Fake.RepoSecret(spec.UserSite, spec.SecretKey); got != w.Keys[3].KeyPEM {
		t.Error("deleted the other app's secret")
	}
}

func TestGitHubAppSaysWhenItStoppedPartWayThroughAStep(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userAppWithRepoKey(t, w)
	w.Fake.Fail(githubfake.Failure{Method: http.MethodDelete, Path: "/repos/octo-user/tools/actions/variables/" + spec.VarID, Times: 1,
		Status: http.StatusInternalServerError})

	// The secret goes, then deleting a variable fails, in the first step.
	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "Stopped part way.", "Partly done:")
	wantLacks(t, "stderr", res.Stderr, "Stopped before changing anything")
}

func TestGitHubAppSetupWritesTheKeyWhenRecordingTheAppFails(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "setup", "--repo", spec.UserRepo, "--apply")
	keyFile := reg.World.UserKeyFile()

	// The App record can't be written, but the key's directory can.
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(reg.World.DataDir(), 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(reg.World.DataDir(), 0o700); err != nil {
			t.Error(err)
		}
	})

	res := reg.Finish(t)
	wantExit(t, res, 1)

	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	wantContains(t, "stderr", res.Stderr, "--import-key-file "+keyFile)
}

func TestGitHubAppDryRunsShowPlaceholdersForValuesNotKnownYet(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		world func(t *testing.T, w *spec.AppWorld)
		args  []string
		want  []string
	}{
		{
			world: func(*testing.T, *spec.AppWorld) {},
			args:  []string{"create", "--key-store", "file"},
			want:  []string{"GitHub App checkmuxer-<random> for", `"name": "checkmuxer-<random>"`, `"redirect_url": "http://127.0.0.1:<port>/callback"`},
		},
		{
			world: func(*testing.T, *spec.AppWorld) {},
			args:  []string{"create", "--owner", spec.AppOrg},
			want: []string{"name=" + spec.VarID + " -f 'value=<app-id>'", "name=" + spec.VarClientID + " -f 'value=<client-id>'",
				"name=" + spec.VarFingerprint + " -f 'value=<new-key-fingerprint>'"},
		},
		{
			world: func(t *testing.T, w *spec.AppWorld) { t.Helper(); w.UserAppFileStore(t) },
			args:  []string{"install", "--repo", spec.UserRepo, "--key-source", "new"},
			want:  []string{"repos/octo-user/tools/actions/variables -f name=" + spec.VarFingerprint + " -f 'value=<new-key-fingerprint>'", "delete the new key's file"},
		},
		{
			world: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
			},
			args: []string{"key", "rotate"},
			want: []string{"-f 'value=<new-key-fingerprint>'", "with the new key, mode 0600"},
		},
	} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		tt.world(t, w)

		res := w.App(t, tt.args...)
		wantExit(t, res, 0)
		wantContains(t, "stdout", res.Stdout, tt.want...)
		wantLacks(t, "stdout", res.Stdout, `\u003c`, "PORT", "value=0 ", "value= ", "value='' ", "with ,")
	}
}

func TestGitHubAppInstallKeepsTheStoredKeyWhenTheKeyFileNamesItAnotherWay(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	// The key store's own file, by another path to it.
	alias := filepath.Dir(keyFile) + "/./" + filepath.Base(keyFile)

	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", alias, "--apply")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "deleting the key file")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	if _, err := os.Stat(keyFile); err != nil {
		t.Errorf("the stored key is gone: %v", err)
	}
}

func TestGitHubAppKeyRotateKeepsTheStoredKeyWhenTheNewKeyFileIsALinkToIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	// The new key put in the store's file, and given by a link to it.
	if err := os.WriteFile(keyFile, []byte(w.Keys[2].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(t.TempDir(), "new.pem")
	if err := os.Symlink(keyFile, link); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "key", "rotate", "--import-key-file", link, "--apply")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "deleting the key file")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	if _, err := os.Stat(keyFile); err != nil {
		t.Errorf("the stored key is gone: %v", err)
	}
}

func TestGitHubAppDeleteRemovesTheCredentialsOfAHolderThatNamesTheAppByIDAndSlugOnly(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	// Given a key the record doesn't know, from another computer, and no
	// client id variable.
	w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[0].KeyPEM)
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarID, strconv.FormatInt(spec.UserAppID, 10))
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarSlug, spec.UserAppSlug)
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[0]))

	res := w.App(t, "delete")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "still hold the app's credentials: octo-user/site")

	res = w.App(t, "delete", "--remove-credentials", "--apply")
	wantExit(t, res, 0)
	wantNoRepoCreds(t, w, spec.UserSite)
}

func TestGitHubAppRecordsTheAppItRegisteredOnARateLimit(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		owner     string
		ownerType string
		args      []string
		fail      githubfake.Failure
		// installed is the repository the app is installed on once GitHub
		// registers it, so the install doesn't wait for the browser.
		installed string
		// recordedAs is what the error says of how the app is recorded,
		// beside the rate limit.
		recordedAs string
		// report is the list of what was done and what wasn't.
		report string
		// finishes says running it again finishes the job, rather than
		// refusing the app it recorded.
		finishes bool
		// gives is the repository running it again gives the app, once it
		// is installed there.
		gives string
	}{
		{
			name: "create, putting the key in the organization's secret", owner: spec.AppOrg, ownerType: "Organization",
			args:       []string{"create", "--owner", spec.AppOrg, "--apply"},
			fail:       rateLimit(http.MethodPut, "/orgs/acme/actions/secrets/"+spec.SecretKey),
			recordedAs: "the app is recorded with key store file",
			finishes:   true,
			report: "Stopped part way.\nDone:\n  - register the app\n  - write its key to a file instead\n  - record the app with key store file\n" +
				"Partly done:\n  - store its key\n",
		},
		{
			name: "setup, putting the key in the organization's secret", owner: spec.AppOrg, ownerType: "Organization",
			args:       []string{"setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--key-store", "org", "--apply"},
			fail:       rateLimit(http.MethodPut, "/orgs/acme/actions/secrets/"+spec.SecretKey),
			recordedAs: "the app is recorded with key store file",
			finishes:   true, gives: spec.OrgRepo,
			report: "Stopped part way.\nDone:\n  - register the app\n  - write its key to a file instead\n  - record the app with key store file\n" +
				"Partly done:\n  - store its key\n",
		},
		{
			name: "setup, giving the repository the app's credentials", owner: spec.AppUser, ownerType: "User",
			args: []string{"setup", "--repo", spec.UserRepo, "--apply"}, installed: spec.UserRepo,
			fail: githubfake.Failure{Method: http.MethodPut, PathPrefix: "/repos/octo-user/tools/actions/secrets/", Times: 1,
				Status: http.StatusForbidden, Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			reg := spec.StartRegistration(t, tt.owner, tt.ownerType, tt.args...)
			reg.World.Fake.Fail(tt.fail)

			if tt.installed != "" {
				reg.World.Fake.Install(33, tt.owner, "selected", tt.installed)
			}

			res := reg.Finish(t)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "rate limit")

			// B1: GitHub registered the app, so the record holds it, and its
			// key is in the file the output names.
			if apps := reg.World.Record(t); len(apps) != 1 || apps[0].ID != 33 || apps[0].Slug != "checkmuxer-new" {
				t.Fatalf("record = %+v", apps)
			}

			if tt.recordedAs != "" {
				wantContains(t, "stderr", res.Stderr, tt.recordedAs)
			}

			// B4: it lists what it did, the fallback included, and what it
			// didn't.
			if tt.report != "" {
				wantContains(t, "stderr", res.Stderr, tt.report)
			}

			m := regexp.MustCompile(`Wrote the private key \S+ to (\S+), so it isn't lost`).FindStringSubmatch(res.Stderr)
			if m == nil {
				t.Fatalf("stderr names no key file:\n%s", res.Stderr)
			}

			if got := readFile(t, m[1]); got != spec.Keys(t)[3].KeyPEM {
				t.Errorf("the key isn't in %s", m[1])
			}

			if tt.gives != "" {
				reg.World.Fake.Install(33, tt.owner, "selected", tt.gives)
			}

			// Running it again finds the app recorded, rather than
			// registering a second one.
			again := reg.World.App(t, tt.args...)
			if !tt.finishes {
				wantExit(t, again, 1)
				wantContains(t, "stderr", again.Stderr, "checkmuxer-new")

				return
			}

			// B5: it puts the key it left in the file in the organization's
			// secret, and records the app with store org.
			wantExit(t, again, 0)
			wantLacks(t, "stderr", again.Stderr, "registration page")

			apps := reg.World.Record(t)
			if len(apps) != 1 || apps[0].ID != 33 || apps[0].KeyStore != "org" || apps[0].KeyFile != "" {
				t.Fatalf("record = %+v", apps)
			}

			if sec, ok := reg.World.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok || sec.Value != spec.Keys(t)[3].KeyPEM {
				t.Errorf("%s's secret doesn't hold the app's key", spec.AppOrg)
			}

			if _, err := os.Stat(m[1]); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the key file %s is still there: %v", m[1], err)
			}

			// B7: setup then installs the app as it would have.
			if tt.gives != "" {
				for _, p := range reg.World.CredsProblems(tt.gives, spec.NewApp(tt.owner)) {
					t.Error(p)
				}
			}
		})
	}
}

func TestGitHubAppKeyRotateDoesntCountAStepDoneAfterARateLimit(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, PathPrefix: "/repos/octo-user/", Times: 1,
		Status: http.StatusForbidden, Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour})

	res := w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply")
	wantExit(t, res, 1)

	// B1: no holder took the new key, so giving it to them is only partly
	// done, not done.
	wantContains(t, "stderr", res.Stderr, "rate limit", "Done:\n  - get the new key\nPartly done:\n  - give it to every holder of ")
}

func TestGitHubAppCreateChangesNothingOnThisComputerAfterARateLimit(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Fail(rateLimit(http.MethodGet, "/orgs/acme"))

	res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "file", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "rate limit")
	wantLacks(t, "stderr", res.Stderr, "Required user action")

	// B1: nothing is recorded, nor the browser opened, after it.
	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}

	if opened := w.Opened(t); len(opened) != 0 {
		t.Errorf("opened %v", opened)
	}
}

func TestGitHubAppCreateWaitsOutAShortRateLimitOnTheAppsCredentials(t *testing.T) {
	t.Parallel()

	// The code GitHub gives for the new app's id and key works once, so a
	// short rate limit on it is waited out rather than lose them.
	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")
	reg.World.Fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/app-manifests/", Times: 1,
		Status: http.StatusTooManyRequests, Header: map[string]string{"Retry-After": "1"}})

	res := reg.Finish(t)
	wantExit(t, res, 0)

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].ID != 33 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppCreateSaysTheAppMayBeRegisteredOnALongRateLimit(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")
	reg.World.Fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/app-manifests/", Times: 1,
		Status: http.StatusForbidden, Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour})

	res := reg.Finish(t)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "POST /app-manifests/CODE/conversions hit GitHub's rate limit", "GitHub may have registered the app", "/settings/apps")
	wantLacks(t, "stderr", res.Stderr, "nothing was registered", "Stopped before changing anything")
	// B4: the registration GitHub may have made is listed.
	wantContains(t, "stderr", res.Stderr, "Stopped part way.\nPartly done:\n  - register the app\nNot done:\n  - store its key\n  - record the app\n")
}

func TestGitHubAppCreateSaysTheAppIsRegisteredWhenGitHubsAnswerIsUnusable(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		edit func(*githubfake.ManifestApp)
		want string
	}{
		{name: "no key", edit: func(m *githubfake.ManifestApp) { m.PEM = "" }, want: "GitHub may have registered the app"},
		{name: "no client id", edit: func(m *githubfake.ManifestApp) { m.ClientID = "" }, want: "GitHub may have registered the app"},
		{name: "a key that isn't one", edit: func(m *githubfake.ManifestApp) { m.PEM = "nope" }, want: "the key GitHub gave for " + spec.NewAppSlug},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewRegistrationWorldWith(t, spec.AppUser, "User", tt.edit)
			res := w.StartRegistration(t, "create", "--key-store", "file", "--no-browser", "--apply").Finish(t)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want, "/settings/apps")
			// B4: the app GitHub registered is listed.
			wantLacks(t, "stderr", res.Stderr, "nothing was registered", "Stopped before changing anything")
			wantContains(t, "stderr", res.Stderr, "Stopped part way.\nPartly done:\n  - register the app\nNot done:\n  - store its key\n  - record the app\n")
		})
	}
}

// A --fingerprint that names no key of the app isn't taken for a rotation to finish.
func TestGitHubAppKeyRotateRefusesAMistypedOldKeyWithForgetKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[1])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	newKey := w.WriteKey(t, "new.pem", w.Keys[1])

	res := w.App(t, "key", "rotate", "--fingerprint", "SHA256:mistypedAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "--forget-key", "--import-key-file", newKey, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "nothing holds the key SHA256:mistypedAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	wantNoChanges(t, w)
}
