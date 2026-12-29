package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestGitHubAppSetupWithoutApplyRegistersNothing(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "setup", "--repo", spec.UserRepo)
	wantExit(t, res, 0)

	// B1: setup's dry run, store none for a personal account's repository.
	wantContains(t, "stdout", res.Stdout, `"name": "checkmuxer-`, "key store none", "keep the key in memory",
		"Nothing was registered", "Would then install it on octo-user/tools, and give octo-user/tools the app's credentials")
	wantNoChanges(t, w)

	if w.Record(t) != nil {
		t.Error("wrote the App record")
	}
}

func TestGitHubAppSetupForAnOrganizationsRepository(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--apply")
	reg.Register(t)
	reg.Proc.WaitForStdout(t, installMsg)
	reg.World.Fake.Install(spec.NewAppID, spec.AppOrg, "selected", spec.OrgRepo)

	res := reg.Proc.Wait()
	wantExit(t, res, 0)

	// Store org, the default on a paid plan: the organization's secret,
	// made visible to the repository.
	sec, ok := reg.World.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if !ok || sec.Value != spec.Keys(t)[3].KeyPEM || !slices.Equal(sec.Repos, []int64{201}) {
		t.Errorf("secret = %+v, %v", sec, ok)
	}

	wantNoRepoCreds(t, reg.World, spec.OrgRepo)

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].KeyStore != "org" {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppSetupNamesInstalledWhenItStopsAfterFindingTheApp(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--apply")
	reg.World.Fake.Install(spec.NewAppID, spec.AppOrg, "selected", spec.OrgRepo)
	reg.World.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/orgs/" + spec.AppOrg + "/actions/variables/" + spec.VarID, Times: 1,
		Status: http.StatusInternalServerError, Body: "Internal Server Error",
	})
	reg.Register(t)

	res := reg.Proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "install --repo "+spec.OrgRepo+" --installed --apply")
}

func TestGitHubAppSetupOffersInstallWithInstalled(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--apply")
	reg.World.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/repos/" + spec.OrgRepo + "/installation", Times: 1,
		Status: http.StatusInternalServerError, Body: "Internal Server Error",
	})
	reg.Register(t)

	res := reg.Proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "then finish with `install --installed`:")
}

func TestGitHubAppSetupRefusesARepositoryOfAnotherOwner(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "setup", "--owner", spec.AppOrg, "--repo", spec.UserRepo)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "octo-user/tools belongs to octo-user, not acme")
}

func TestGitHubAppKeyRotateWithoutApplyChangesNothing(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	res := w.App(t, "key", "rotate")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Would replace the key "+spec.Fingerprint(t, w.Keys[0]), spec.UserRepo, "Nothing was changed")
	wantNoChanges(t, w)

	if got := readFile(t, keyFile); got != w.Keys[0].KeyPEM {
		t.Error("the stored key changed")
	}
}

func TestGitHubAppKeyRotateGeneratesTheNewKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	opts := w.Options()
	opts.Timeout = installTimeout

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "key", "rotate", "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting for the key's download"))

	download := filepath.Join(w.Downloads(), spec.UserAppSlug+".2026-12-19.private-key.pem")
	if err := os.WriteFile(download, []byte(w.Keys[2].KeyPEM), 0o644); err != nil { //nolint:gosec // As the browser writes it.
		t.Fatal(err)
	}

	res := proc.Wait()
	wantExit(t, res, 0)
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	if got := readFile(t, keyFile); got != w.Keys[2].KeyPEM {
		t.Error("the stored key isn't the new one")
	}

	if _, err := os.Stat(download); !os.IsNotExist(err) {
		t.Error("the download is still there")
	}
}

func TestGitHubAppKeyRotateForTheOrganizationsSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])

	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	if res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply"); res.ExitCode != 0 {
		t.Fatalf("install: %s", res.Stderr)
	}

	res := w.App(t, "key", "rotate", "--owner", spec.AppOrg, "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply")
	wantExit(t, res, 0)

	// B17: the secret gets the new key and keeps its visibility.
	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if sec.Value != w.Keys[3].KeyPEM || sec.Visibility != "selected" || !slices.Equal(sec.Repos, []int64{201}) {
		t.Errorf("secret = %+v", sec)
	}

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); v.Value != spec.Fingerprint(t, w.Keys[3]) || !slices.Equal(v.Repos, []int64{201}) {
		t.Errorf("fingerprint variable = %+v", v)
	}
}

func TestGitHubAppKeyRotateKeepsTheOrganizationsSecretVisibleToARepositoryTheListingLeavesOut(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{ExtraOrgRepos: []githubfake.Repo{{Name: "hidden", ID: 203, Visibility: "private", Unlisted: true}}})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected", Repos: []int64{201, 203}})

	res := w.App(t, "key", "rotate", "--owner", spec.AppOrg, "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply")
	wantExit(t, res, 0)

	// The secret gets the new key, visible to the repositories GitHub lists
	// for it, the one the listing of the organization's leaves out included.
	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if sec.Value != w.Keys[3].KeyPEM || !slices.Equal(sec.Repos, []int64{201, 203}) {
		t.Errorf("secret = %+v", sec)
	}
}

func TestGitHubAppInstallOrgKeepsTheSecretVisibleToARepositoryTheListingLeavesOut(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{ExtraOrgRepos: []githubfake.Repo{{Name: "hidden", ID: 203, Visibility: "private", Unlisted: true}}})
	w.OrgAppOrgStore(t)
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected", Repos: []int64{203}})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)

	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if !slices.Contains(sec.Repos, 203) || !slices.Contains(sec.Repos, 201) || !slices.Contains(sec.Repos, 202) {
		t.Errorf("the secret is visible to %v", sec.Repos)
	}
}

func TestGitHubAppKeyRotateDoesNotSayNothingHoldsAKeyARepositoryItCannotReadMayHold(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Unreadable(spec.UserSite)

	res := w.App(t, "key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[2]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "can't read "+spec.UserSite, "403", "may be all that holds the key")
	wantNoChanges(t, w)
}

func TestGitHubAppKeyListDoesNotSayNothingHoldsAKeyARepositoryItCannotReadMayHold(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Unreadable(spec.UserSite)

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "maybe held by "+spec.UserSite)
	wantLacks(t, "stdout", res.Stdout, "held by nothing,")
	wantContains(t, "stderr", res.Stderr, "can't read "+spec.UserSite, "403")
}

func TestGitHubAppInstallDoesNotCallAStoredKeyBadWhenGitHubCannotCheckIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/app", Times: 1, Status: http.StatusInternalServerError})

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "record", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "can't check whether the key")
	wantLacks(t, "stderr", res.Stderr, "doesn't work as the app")
	wantNoChanges(t, w)
}

func TestGitHubAppUninstallSaysADeletedAppIsGone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "is already gone on GitHub")
	wantLacks(t, "stdout", res.Stdout, "remove "+spec.UserRepo+" from it there")
	wantLacks(t, "stderr", res.Stderr, "done in the browser")
}

func TestGitHubAppUninstallDoesNotSendToTheKeysOfADeletedApp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantLacks(t, "stderr", res.Stderr, "still signs as the app")
	wantLacks(t, "stdout", res.Stdout, "key_pairs", "key forget")

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == spec.Fingerprint(t, w.Keys[2]) {
			t.Errorf("the record still holds the deleted app's key: %+v", k)
		}
	}
}

func TestGitHubAppKeyListKeepsAnUnreadableHolderRecordedInAnotherCase(t *testing.T) {
	t.Parallel()

	held := "Octo-User/site"
	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, held)
	w.Unreadable(spec.UserSite)

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantLacks(t, "stderr", res.Stderr, "dropping it as a holder")

	if got := w.Record(t)[0].Keys[0].Holders; !slices.Equal(got, []string{held}) {
		t.Errorf("holders = %v", got)
	}
}

func TestGitHubAppStopsReadingAtARateLimit(t *testing.T) {
	t.Parallel()

	limited := func(path string) githubfake.Failure {
		return githubfake.Failure{
			Method: http.MethodGet, Path: path, Times: 1, Status: http.StatusForbidden,
			Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour,
		}
	}

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Fail(limited("/app"))

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 1)
	wantLacks(t, "stderr", res.Stderr, "can't use the stored key")

	w = spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Fail(limited("/repos/" + spec.UserSite + "/actions/variables"))

	res = w.App(t, "key", "list")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "rate limit")
	wantLacks(t, "stderr", res.Stderr, "can't read")
}

func TestGitHubAppUninstallFromARepositoryOfADeletedOrganizationAppNeedsNoAdminOrg(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})

	keyFile := w.WriteKey(t, "org.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true, Holders: []string{spec.OrgRepo}}))
	w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])
	w.Fake.DeleteApp(spec.OrgAppID)
	w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

	res := w.App(t, "uninstall", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "is already gone on GitHub")
}

func TestGitHubAppInstallDoesNotAskForTheBrowserAfterARateLimit(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[0].KeyPEM)
	w.Fake.SetRepoVariable(spec.UserRepo, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[0]))
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/app", Times: 1, Status: http.StatusForbidden,
		Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour,
	})

	res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "rate limit")
	wantLacks(t, "stderr", res.Stderr, "no key at hand")
}

func TestGitHubAppUninstallSaysARateLimitOnce(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/repos/" + spec.UserSite + "/actions/variables", Times: 1, Status: http.StatusForbidden,
		Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour,
	})

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 1)

	if n := strings.Count(res.Stderr, "hit GitHub's rate limit"); n != 1 {
		t.Errorf("stderr says the rate limit %d times:\n%s", n, res.Stderr)
	}
}

func TestGitHubAppUninstallOfAWholeOrganizationSaysARateLimitOnce(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.WriteKey(t, "org.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true, Holders: []string{spec.AppOrg}}))
	w.SetOrgCreds(t)
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/repos/" + spec.OrgSite + "/actions/variables", Times: 1, Status: http.StatusForbidden,
		Body: "API rate limit exceeded for user ID 1.", ResetIn: time.Hour,
	})

	res := w.App(t, "uninstall", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 1)

	if n := strings.Count(res.Stderr, "hit GitHub's rate limit"); n != 1 {
		t.Errorf("stderr says the rate limit %d times:\n%s", n, res.Stderr)
	}
}

func TestGitHubAppInstallRefusesADeletedApp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "repo", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "is deleted on GitHub", "delete --owner "+spec.AppUser+" --remove-credentials --apply")
	wantNoChanges(t, w)

	for _, args := range [][]string{
		{"--key-source", "record"},
		{"--import-key-file", w.WriteKey(t, "app.pem", w.Keys[2])},
	} {
		res = w.App(t, append([]string{"install", "--repo", spec.UserSite, "--apply"}, args...)...)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "is deleted on GitHub", "delete --owner "+spec.AppUser+" --remove-credentials --apply")
	}
}

func TestGitHubAppKeyListOfAnAppWithNoKeysNamesWhatItCannotRead(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))
	w.Unreadable(spec.UserSite)

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "has no keys checkmuxer knows of")
	wantContains(t, "stderr", res.Stderr, "can't read "+spec.UserSite, "403")
}

func TestGitHubAppInstallWithANewKeyRefusesADeletedOrganizationApp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.WriteKey(t, "org.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true}))
	w.Fake.DeleteApp(spec.OrgAppID)

	res := w.App(t, "install", "--org", spec.AppOrg, "--key-source", "new", "--no-browser", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "is deleted on GitHub", "delete --owner "+spec.AppOrg+" --remove-credentials --apply")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallOfADeletedAppTheRecordLacksDoesNotSayToDeleteIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.DeleteApp(spec.UserAppID)

	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", w.WriteKey(t, "app.pem", w.Keys[0]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "isn't in the App record, is deleted on GitHub", "github app create --apply")
	wantLacks(t, "stderr", res.Stderr, "delete --owner")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallDryRunWithANewKeyPromisesNoEnterStep(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "new", "--no-browser")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "wait for Enter")
}

func TestGitHubAppInstallOrgSaysWhichStoredKeyDoesNotWork(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.WriteKey(t, "org.pem", w.Keys[3])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[3]), Stored: true}))

	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "would go in "+spec.AppOrg+"'s secret, doesn't work as the app")
	wantNoChanges(t, w)
}

// transferredAppWorld records the user's app, with its key in a file, as
// the user's, though GitHub says it now belongs to another account.
func transferredAppWorld(t *testing.T) *spec.AppWorld {
	t.Helper()

	const id = 44

	w := spec.NewAppWorld(t, spec.WorldOptions{ExtraApps: []githubfake.App{{
		ID: id, Slug: "checkmuxer-moved", ClientID: "Iv23moved", Owner: spec.AppOrg, OwnerType: "Organization",
		Keys: spec.PublicKeys(spec.Keys(t)[3]),
	}}})

	keyFile := w.UserAppFileStore(t)
	if err := os.WriteFile(keyFile, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", id, "checkmuxer-moved", "Iv23moved", "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[3]), Stored: true}))
	w.Fake.Install(id, spec.AppUser, "selected", spec.UserRepo)

	return w
}

func TestGitHubAppRefusesTheStoredKeyOfAnAppAnotherAccountOwns(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"install", "--repo", spec.UserRepo, "--apply"},
		{"install", "--repo", spec.UserRepo, "--key-source", "record", "--apply"},
	} {
		w := transferredAppWorld(t)

		res := w.App(t, args...)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "belongs to acme, not octo-user")

		if _, ok := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); ok {
			t.Errorf("%v set the secret", args)
		}
	}
}

func TestGitHubAppUninstallLeavesTheStoredKeyOfAnAppAnotherAccountOwnsUnused(t *testing.T) {
	t.Parallel()

	w := transferredAppWorld(t)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "can't use the stored key", "belongs to acme, not octo-user")

	// Signed with that key, the app could have been uninstalled by API.
	if len(w.Fake.Installations()) != 1 {
		t.Errorf("installations = %+v", w.Fake.Installations())
	}
}

func TestGitHubAppDeleteRemovesTheOrganizationsCredentials(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.DeleteApp(spec.OrgAppID)

	res := w.App(t, "delete", "--owner", spec.AppOrg, "--remove-credentials", "--apply")
	wantExit(t, res, 0)

	if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); ok {
		t.Error("the organization's secret is still there")
	}

	for _, name := range spec.AppVars() {
		if _, ok := w.Fake.OrgVariable(spec.AppOrg, name); ok {
			t.Errorf("%s is still there", name)
		}
	}
}

func TestGitHubAppUninstallWithoutApplyChangesNothing(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "uninstall", "--org", spec.AppOrg)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "would run: GH_HOST=github.example gh api --method DELETE orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY", "Nothing was changed")
	wantNoChanges(t, w)

	res = w.App(t, "install", "--org", spec.AppOrg)
	wantExit(t, res, 0)
	wantNoChanges(t, w)
}

func TestGitHubAppCreateKeepsTheKeyWhenStoringItFails(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--apply")
	reg.World.Fake.Fail(githubfake.Failure{Method: http.MethodPut, PathPrefix: "/orgs/acme/actions/secrets/" + spec.SecretKey, Times: 1,
		Status: http.StatusInternalServerError, Body: "boom"})

	res := reg.Finish(t)
	wantExit(t, res, 1)

	// The key goes to a file rather than being lost, and the app is
	// recorded with store file.
	keyFile := filepath.Join(reg.World.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	wantContains(t, "stderr", res.Stderr, "so it is in "+keyFile)

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile {
		t.Errorf("record = %+v", apps)
	}
}

// orgAppFileStore records the organization's app with store file, its key
// Keys[1] in a file.
func orgAppFileStore(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	keyFile := w.WriteKey(t, "acme.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true}))
}

func TestGitHubAppInstallAndUninstallForAnOrganizationWithTheStoredKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	orgAppFileStore(t, w)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// B20: the stored key goes in the organization's secret.
	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Value != w.Keys[1].KeyPEM {
		t.Errorf("secret = %+v", sec)
	}

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); v.Value != spec.Fingerprint(t, w.Keys[1]) || v.Visibility != "all" {
		t.Errorf("fingerprint variable = %+v", v)
	}

	// With the key at hand, uninstall takes the installation away by API;
	// the stored key stays.
	res = w.App(t, "uninstall", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "$ DELETE /app/installations/", "stays in key store file")

	if len(w.Fake.Installations()) != 0 {
		t.Error("the app is still installed")
	}

	if w.Opened(t) != nil {
		t.Errorf("opened %v", w.Opened(t))
	}
}

func TestGitHubAppInstallForAnOrganizationKeepsItsSecretWithoutForce(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "install", "--org", spec.AppOrg, "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "acme has the app's secret already, with the key "+spec.Fingerprint(t, w.Keys[1]), "--force")
	wantNoChanges(t, w)

	res = w.App(t, "install", "--org", spec.AppOrg, "--key-source", "repo")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--key-source repo is for one repository")
}

func TestGitHubAppUninstallKeepsTheStoredKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "stays in key store file")
	wantLacks(t, "stderr", res.Stderr, "held by nothing")
	wantNoRepoCreds(t, w, spec.UserRepo)
}

func TestGitHubAppInstallNamesAnAppMadeElsewhere(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	keyFile := w.WriteKey(t, "octo.pem", w.Keys[0])

	// I10: --client-id with a key, checked by GET /app.
	res := w.App(t, "install", "--repo", spec.UserRepo, "--client-id", spec.UserAppClientID, "--import-key-file", keyFile, "--apply")
	wantExit(t, res, 0)
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	if apps := w.Record(t); len(apps) != 1 || apps[0].Slug != spec.UserAppSlug || apps[0].ID != spec.UserAppID {
		t.Errorf("record = %+v", apps)
	}

	// The organization's app can't go on the user's repository.
	res = w.App(t, "install", "--repo", spec.UserSite, "--id", "22", "--import-key-file", w.WriteKey(t, "acme.pem", w.Keys[1]))
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "the app checkmuxer-acme belongs to acme, not octo-user")
}

func TestGitHubAppUsesGhsOnlyHost(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	delete(w.Env, "GH_HOST")
	delete(w.Env, "GITHUB_SERVER_URL")

	// I14: gh is logged in to github.example alone, so that is the host, and
	// its token is the one the calls are made with. GITHUB_API_URL, which
	// names the fake, says only where its API is.
	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 0)

	token := false

	for _, r := range w.GHRuns(t) {
		if r.GHHost != spec.AppHost && (len(r.Args) < 2 || r.Args[0] != "auth") {
			t.Errorf("gh ran with GH_HOST %q: %v", r.GHHost, r.Args)
		}

		token = token || r.Line() == "gh auth token --hostname "+spec.AppHost
	}

	if !token {
		t.Errorf("no gh auth token --hostname %s in %v", spec.AppHost, w.GHRuns(t))
	}
}

func TestGitHubAppWarnsWhenTheBrowserOrStoredKeyFails(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	w.Env["BROWSER"] = "false"

	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "delete", "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "can't read the stored key", "couldn't open a browser")
	wantContains(t, "stdout", res.Stdout, spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/advanced")
}

func TestGitHubAppSetupForTheCurrentRepository(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Env["CHECKMUXER_SPEC_GH_REPO"] = spec.UserRepo

	res := w.App(t, "setup", "--current-repo")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Using the working directory's repository, octo-user/tools.", "Would then install it on octo-user/tools")
}

func TestGitHubAppKeyCommandsRefuse(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		store string
		keys  func(w *spec.AppWorld) []spec.KeyRecord
		args  []string
		want  string
	}{
		{"rotate with store none and no --key", "none", nil, []string{"key", "rotate"}, "keeps no key (key store none)"},
		{"rotate an orphaned key", "none", func(w *spec.AppWorld) []spec.KeyRecord {
			return []spec.KeyRecord{{FP: spec.Fingerprint(t, w.Keys[2]), Orphaned: true}}
		}, []string{"key", "rotate", "--fingerprint", "ORPHAN"}, "is orphaned, so nothing holds it"},
		{"rotate a key nothing holds", "none", nil, []string{"key", "rotate", "--fingerprint", "SHA256:xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}, "nothing holds the key SHA256:xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		{"forget the stored key", "file", func(w *spec.AppWorld) []spec.KeyRecord {
			return []spec.KeyRecord{{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true}}
		}, []string{"key", "forget", "--fingerprint", "STORED"}, "is the one in key store file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})

			var keys []spec.KeyRecord
			if tt.keys != nil {
				keys = tt.keys(w)
			}

			w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, tt.store, "", keys...))

			args := slices.Clone(tt.args)
			for i, a := range args {
				switch a {
				case "ORPHAN":
					args[i] = spec.Fingerprint(t, w.Keys[2])
				case "STORED":
					args[i] = spec.Fingerprint(t, w.Keys[0])
				}
			}

			res := w.App(t, append(args, "--apply")...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want)
			wantNoChanges(t, w)
		})
	}
}

func TestGitHubAppKeyListWithNoKeys(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "has no keys checkmuxer knows of", spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/key_pairs")
}

func TestGitHubAppInstallRefusesARepositoryItCantSetUp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{ExtraRepos: []githubfake.Repo{
		{Name: "old", ID: 103, Visibility: "private", Archived: true},
		{Name: "shared", ID: 104, Visibility: "private", NotAdmin: true},
	}})
	w.UserAppFileStore(t)

	for repo, want := range map[string]string{
		spec.AppUser + "/old":     "octo-user/old is archived",
		spec.AppUser + "/shared":  "octo-user isn't an admin of octo-user/shared",
		spec.AppUser + "/missing": "octo-user/missing doesn't exist, or octo-user can't see it",
		"nobody/repo":             "nobody/repo doesn't exist",
	} {
		res := w.App(t, "install", "--repo", repo, "--apply")
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, want)
	}

	res := w.App(t, "create", "--owner", "nobody")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "there is no account nobody on github.example")
	wantNoChanges(t, w)
}

func TestGitHubAppRefusesAnAppIDVariableThatIsntANumber(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})

	// Given no App record, and an id variable that names no app.
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarID, "12x")
	w.Fake.SetRepoVariable(spec.UserSite, spec.VarSlug, spec.UserAppSlug)

	res := w.App(t, "uninstall", "--repo", spec.UserSite)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.UserSite+"'s variables: "+spec.VarID+` is "12x", not an app id`)
}
