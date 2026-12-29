package spec_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// userAppWithRepoKey records the user's app, store file with Keys[0], and
// gives UserRepo a key of its own, Keys[2], with the app installed on it
// alone.
func userAppWithRepoKey(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	w.UserAppFileStore(t)

	rec := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file",
		w.UserKeyFile(),
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true},
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2]), Holders: []string{spec.UserRepo}})
	w.WriteRecord(t, rec)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
}

func TestGitHubAppUninstallRemovesAllTracesFromTheRepository(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userAppWithRepoKey(t, w)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	fp := spec.Fingerprint(t, w.Keys[2])

	res := w.App(t, "uninstall", "--repo", spec.UserRepo)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "would run: GH_HOST=github.example gh api --method DELETE repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY")
	wantNoChanges(t, w)

	res = w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)

	// B5: its secret and variables deleted, and, as its installation's only
	// repository, the app uninstalled by API with the stored key.
	wantNoRepoCreds(t, w, spec.UserRepo)

	if insts := w.Fake.Installations(); len(insts) != 0 {
		t.Errorf("installations = %v", insts)
	}

	wantContains(t, "stdout", res.Stdout, "$ DELETE /app/installations/")

	// B18: its key, held by nothing now, is orphaned, and its page opened.
	wantContains(t, "stderr", res.Stderr, "the key "+fp+" is now held by nothing")
	wantContains(t, "stdout", res.Stdout, "checkmuxer github app key forget --owner octo-user --fingerprint "+fp+" --apply")

	if opened := w.Opened(t); !slices.Contains(opened, spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/key_pairs") {
		t.Errorf("opened %v", opened)
	}

	apps := w.Record(t)
	for _, k := range apps[0].Keys {
		if k.Fingerprint == fp && (!k.Orphaned || len(k.Holders) != 0) {
			t.Errorf("the key isn't orphaned: %+v", k)
		}
	}
}

func TestGitHubAppUninstallForgetsTheOrphanedKeyWithForgetKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userAppWithRepoKey(t, w)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--forget-key", "--apply")
	wantExit(t, res, 0)

	// The app isn't installed there, and the key is dropped at once, its page
	// still opened.
	wantContains(t, "stdout", res.Stdout, "isn't installed on octo-user/tools")

	if opened := w.Opened(t); len(opened) != 1 {
		t.Errorf("opened %v", opened)
	}

	if apps := w.Record(t); len(apps[0].Keys) != 1 || apps[0].Keys[0].Fingerprint != spec.Fingerprint(t, w.Keys[0]) {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppUninstallLeavesAKeyHeldElsewhere(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userAppWithRepoKey(t, w)

	// B21: another repository holds the key, unknown to the record, as one
	// set up from another computer would.
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "still held by octo-user/site")
	wantLacks(t, "stderr", res.Stderr, "held by nothing")

	if w.Opened(t) != nil {
		t.Errorf("opened %v", w.Opened(t))
	}
}

func TestGitHubAppUninstallOpensTheInstallationsSettingsWhenOtherRepositoriesHaveIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	userAppWithRepoKey(t, w)
	id := w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--forget-key", "--apply")
	wantExit(t, res, 0)

	wantOpened(t, w,
		spec.AppServer+"/settings/installations/"+itoa(id),
		spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/key_pairs")

	if len(w.Fake.Installations()) != 1 {
		t.Error("uninstalled the app from every repository")
	}
}

func TestGitHubAppUninstallTakesTheRepositoryOffTheOrganizationsSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	if res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply"); res.ExitCode != 0 {
		t.Fatalf("install: %s", res.Stderr)
	}

	res := w.App(t, "uninstall", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)

	sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if !ok || len(sec.Repos) != 0 {
		t.Errorf("secret = %+v, %v", sec, ok)
	}

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, "CHECKMUXER_APP_ID"); len(v.Repos) != 0 {
		t.Errorf("variable = %+v", v)
	}

	// B8: uninstall never orphans the organization's key.
	wantLacks(t, "stderr", res.Stderr, "held by nothing")
}

func TestGitHubAppUninstallForAWholeOrganization(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	id := w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.SetRepoCreds(t, spec.OrgSite, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[3])

	res := w.App(t, "uninstall", "--org", spec.AppOrg, "--forget-key", "--apply")
	wantExit(t, res, 0)

	// B20: the organization's secret and variables deleted, the
	// installation's page opened with no key at hand, and repositories
	// with their own credentials listed.
	if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); ok {
		t.Error("the organization's secret is still there")
	}

	if _, ok := w.Fake.OrgVariable(spec.AppOrg, "CHECKMUXER_APP_ID"); ok {
		t.Error("the organization's variables are still there")
	}

	wantOpened(t, w,
		spec.AppServer+"/organizations/acme/settings/installations/"+itoa(id),
		spec.AppServer+"/organizations/acme/settings/apps/"+spec.OrgAppSlug+"/key_pairs")

	wantContains(t, "stdout", res.Stdout, "checkmuxer github app uninstall --repo acme/web --apply")
}

func TestGitHubAppUninstallForAnOrganizationListsUntiedRepositoriesApart(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.SetRepoCreds(t, spec.OrgSite, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[3])
	// A variable that names no app.
	w.Fake.SetRepoVariable(spec.OrgRepo, "CHECKMUXER_APP_ID", "")

	res := w.App(t, "uninstall", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)

	own, untied, found := strings.Cut(res.Stdout, "Check these first")
	if !found {
		t.Fatalf("stdout = %q, want the untied repositories apart", res.Stdout)
	}

	wantContains(t, "the tied ones", own, "uninstall --repo "+spec.OrgSite+" --apply")
	wantLacks(t, "the tied ones", own, "uninstall --repo "+spec.OrgRepo+" ")
	wantContains(t, "the untied ones", untied, "uninstall --repo "+spec.OrgRepo+" --apply")
}

func TestGitHubAppDeleteListsHoldersAndRemovesThemWithRemoveCredentials(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2]), Orphaned: true}))
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	// B6: listed with a warning, without --remove-credentials.
	res := w.App(t, "delete")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "still hold the app's credentials: octo-user/site")
	wantContains(t, "stdout", res.Stdout, "would open the app's Advanced settings")
	wantNoChanges(t, w)

	res = w.App(t, "delete", "--remove-credentials", "--apply")
	wantExit(t, res, 0)
	wantNoRepoCreds(t, w, spec.UserSite)
	wantContains(t, "stdout", res.Stdout, "Dropping the orphaned key "+spec.Fingerprint(t, w.Keys[2]))

	if opened := w.Opened(t); len(opened) != 1 || opened[0] != spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/advanced" {
		t.Errorf("opened %v", opened)
	}

	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppDeleteWaitsForTheAppToGoBeforeDeletingItsKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)

	opts := w.Options()
	opts.Timeout = installTimeout

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "delete", "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting until it is deleted"))

	if _, err := os.Stat(keyFile); err != nil {
		t.Fatal("deleted the key before the app")
	}

	w.Fake.DeleteApp(spec.UserAppID)

	res := proc.Wait()
	wantExit(t, res, 0)

	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}
}

func TestGitHubAppDeleteKeepsAStoredKeyItCantRead(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)

	if err := os.WriteFile(keyFile, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "delete", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stdout", res.Stdout, "Required user action: delete the app there")
	wantContains(t, "stderr", res.Stderr, "the stored key and the app's record are kept", "checkmuxer github app delete --owner octo-user")

	if _, err := os.Stat(keyFile); err != nil {
		t.Errorf("deleted the stored key: %v", err)
	}

	if len(w.Record(t)) != 1 {
		t.Errorf("record = %+v", w.Record(t))
	}

	// Once the operator has deleted the app and the key, delete finishes.
	w.Fake.DeleteApp(spec.UserAppID)

	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}

	res = w.App(t, "delete", "--apply", "--no-browser")
	wantExit(t, res, 0)

	if len(w.Record(t)) != 0 {
		t.Errorf("record = %+v", w.Record(t))
	}
}

func TestGitHubAppUninstallSettlesTheKeyOnARetryAfterTheSecretWentFirst(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	fp2 := spec.Fingerprint(t, w.Keys[2])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true}, spec.KeyRecord{FP: fp2, Holders: []string{spec.UserRepo}}))

	// An earlier run deleted the secret, and stopped before the variables.
	for name, v := range spec.AppVarValues(t, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2]) {
		w.Fake.SetRepoVariable(spec.UserRepo, name, v)
	}

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)

	orphaned := false
	for _, k := range w.Record(t)[0].Keys {
		orphaned = orphaned || (k.Fingerprint == fp2 && k.Orphaned && len(k.Holders) == 0)
	}

	if !orphaned {
		t.Errorf("record = %+v", w.Record(t))
	}
}

func TestGitHubAppDeleteKeepsAStoredKeyGitHubRefuses(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)

	// Keys[3] isn't the app's, so GitHub refuses it, as it does a deleted key.
	if err := os.WriteFile(keyFile, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "delete", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "GitHub refuses the stored key", "the stored key and the app's record are kept")

	if _, err := os.Stat(keyFile); err != nil {
		t.Errorf("deleted the stored key: %v", err)
	}

	if len(w.Record(t)) != 1 {
		t.Errorf("record = %+v", w.Record(t))
	}
}

func TestGitHubAppDeleteSkipsTheBrowserForAnAppAlreadyGone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "delete", "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "already gone")

	if w.Opened(t) != nil {
		t.Errorf("opened %v", w.Opened(t))
	}

	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}
}
