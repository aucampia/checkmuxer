package spec_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	spec "github.com/aucampia/checkmuxer/tests/support/spec"
)

// The output names the key a secret may hold, when the variable naming it is
// gone and setting the secret failed.
func TestGitHubAppInstallNamesTheKeyWhenItsVariableIsGone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[1])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/tools/actions/secrets/" + spec.SecretKey,
		Times: 1, Status: http.StatusInternalServerError})

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "record", "--force", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.Fingerprint(t, w.Keys[1]))
}

// A secret with no fingerprint beside it is written over without --force only
// when a failed install left it, not when the repository moved to the
// organization's secret since.
func TestGitHubAppInstallKeepsASecretSetSinceTheRepositoryMovedToTheOrganizations(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	key := w.WriteKey(t, "org.pem", w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", key,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true}))
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	wantExit(t, w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "record", "--apply"), 0)
	wantExit(t, w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "org", "--force", "--apply"), 0)
	w.Fake.SetRepoSecret(spec.OrgRepo, spec.SecretKey, "set by hand")

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--force")

	if v, _ := w.Fake.RepoSecret(spec.OrgRepo, spec.SecretKey); v != "set by hand" {
		t.Error("wrote over the repository's secret")
	}
}

func TestGitHubAppInstallOrgDoesntCallASecretWithoutItsFingerprintDone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", ""))
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPost, Path: "/orgs/acme/actions/variables", Times: 1, Status: http.StatusInternalServerError})

	key := w.WriteKey(t, "new.pem", w.Keys[3])
	wantExit(t, w.App(t, "install", "--org", spec.AppOrg, "--import-key-file", key, "--apply"), 1)

	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "give --import-key-file")

	wantExit(t, w.App(t, "install", "--org", spec.AppOrg, "--import-key-file", key, "--apply"), 0)

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); v.Value != spec.Fingerprint(t, w.Keys[3]) {
		t.Errorf("fingerprint variable = %q", v.Value)
	}
}

// A rate limit after the secret was set records the holder of an app the
// record didn't have, so running it again needs no --force.
func TestGitHubAppInstallRunsAgainAfterARateLimitWithAnUnrecordedApp(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	// The fingerprint variable is the fourth made.
	limit := rateLimit(http.MethodPost, "/repos/octo-user/tools/actions/variables")
	limit.After = 3
	w.Fake.Fail(limit)
	key := w.WriteKey(t, "given.pem", w.Keys[0])
	args := []string{"install", "--repo", spec.UserRepo, "--client-id", spec.UserAppClientID, "--import-key-file", key, "--apply"}

	wantExit(t, w.App(t, args...), 1)
	wantExit(t, w.App(t, args...), 0)
}

func TestGitHubAppKeyRotateRestoresTheVariablesOfAnOrganizationThatHasTheNewKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	newFP := spec.Fingerprint(t, w.Keys[3])
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[3].KeyPEM, Visibility: "all"})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarFingerprint, githubfake.OrgItem{Value: newFP, Visibility: "all"})
	w.Fake.DeleteOrgVariable(spec.AppOrg, spec.VarSlug)

	res := w.App(t, "key", "rotate", "--owner", spec.AppOrg, "--fingerprint", spec.Fingerprint(t, w.Keys[1]),
		"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply")
	wantExit(t, res, 0)

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); v.Value != spec.OrgAppSlug {
		t.Errorf("slug variable = %q", v.Value)
	}
}

// The command that finishes install --org with a new key is named after a
// rate limit too.
func TestGitHubAppInstallOrgNamesTheNewKeyFileAfterARateLimit(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", ""))
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	w.Fake.Fail(rateLimit(http.MethodPost, "/orgs/acme/actions/variables"))

	proc := w.StartApp(t, "install", "--org", spec.AppOrg, "--key-source", "new", "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting for the key's download"))

	download := filepath.Join(w.Downloads(), spec.OrgAppSlug+".2026-12-19.private-key.pem")
	if err := os.WriteFile(download, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "finish with", "--import-key-file", spec.OrgAppSlug+".2026-12-19.private-key.pem")
}

// The command that finishes key rotate --forget-key runs once the record has
// dropped the old key, though another repository holds another one.
func TestGitHubAppKeyRotateFinishesAfterForgettingTheOldKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	stored := w.WriteKey(t, "stored.pem", w.Keys[2])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", stored,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2]), Stored: true, Holders: []string{spec.UserRepo}}))
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	wantExit(t, w.App(t, "key", "rotate", "--fingerprint", "SHA256:forgottenAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "--forget-key",
		"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply"), 0)
}

// A variable added to only some of the selected repositories is added to the
// rest by running key rotate again.
func TestGitHubAppKeyRotateSelectsAVariableForEveryRepositoryOfTheSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey,
		githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected", Repos: []int64{201, 202}})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarSlug,
		githubfake.OrgItem{Value: spec.OrgAppSlug, Visibility: "selected", Repos: []int64{201}})

	wantExit(t, w.App(t, "key", "rotate", "--owner", spec.AppOrg, "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply"), 0)

	if v, _ := w.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); !slices.Contains(v.Repos, 202) {
		t.Errorf("slug variable is selected for %v", v.Repos)
	}
}

// A holder that can't be written is left out once its fingerprint variable
// is deleted, as the output says.
func TestGitHubAppKeyRotateSaysHowToLeaveOutAHolderItCantWrite(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/site/actions/secrets/" + spec.SecretKey,
		Times: 100, Status: http.StatusForbidden})
	args := []string{"key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[0]), "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply"}

	res := w.App(t, args...)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "if "+spec.UserSite+" can't be written at all")

	w.Fake.DeleteRepoVariable(spec.UserSite, spec.VarFingerprint)
	wantExit(t, w.App(t, args...), 0)
}

// A holder whose fingerprint variable a failed install deleted still counts,
// so its key isn't called orphaned.
func TestGitHubAppDoesntOrphanAKeyARecordedHolderMayStillHave(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fp := spec.Fingerprint(t, w.Keys[0])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: fp, Holders: []string{spec.UserRepo, spec.UserSite}}))
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.DeleteRepoVariable(spec.UserSite, spec.VarFingerprint)

	res := w.App(t, "uninstall", "--repo", spec.UserRepo, "--no-browser", "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "so it isn't called orphaned")

	res = w.App(t, "key", "forget", "--owner", spec.AppUser, "--fingerprint", fp, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.UserSite)
}

// An unreadable holder that the record gives the new key keeps it there.
func TestGitHubAppKeyRotateKeepsAnUnreadableHolderOfTheNewKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
	newFP := spec.Fingerprint(t, w.Keys[2])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", w.UserKeyFile(),
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true, Holders: []string{spec.UserRepo}},
		spec.KeyRecord{FP: newFP, Holders: []string{spec.UserSite}}))
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Unreadable(spec.UserSite)

	res := w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--no-browser", "--apply")
	wantExit(t, res, 0)

	// The unreadable one has the new key, so nothing keeps the old.
	if strings.Contains(res.Stderr, "isn't orphaned") {
		t.Errorf("stderr:\n%s", res.Stderr)
	}

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == newFP && !slices.Contains(k.Holders, spec.UserSite) {
			t.Errorf("the new key's holders are %v", k.Holders)
		}
	}
}

// An organization with the secret and no variable yet still counts as the
// holder the record says it is.
func TestGitHubAppKeyForgetRefusesAKeyAnOrganizationsSecretMayHold(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fp := spec.Fingerprint(t, w.Keys[1])
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "org", "",
		spec.KeyRecord{FP: fp, Holders: []string{spec.AppOrg}}))
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})

	res := w.App(t, "key", "forget", "--owner", spec.AppOrg, "--fingerprint", fp, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "acme holds the key")

	res = w.App(t, "key", "list", "--owner", spec.AppOrg)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "maybe held by acme")
}

// With no holder to give the new key, a run again would be refused, so it
// names the file left to delete instead.
func TestGitHubAppKeyRotateNamesTheFileLeftWhenNothingHoldsTheKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	newKey := w.WriteKey(t, "new.pem", w.Keys[2])

	dir := filepath.Dir(newKey)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	res := w.App(t, "key", "rotate", "--import-key-file", newKey, "--no-browser", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "the rotation is done but for the new key's file")

	if strings.Contains(res.Stderr, "Finish rotating the key with") {
		t.Errorf("stderr:\n%s", res.Stderr)
	}
}

// A repository added to the organization's secret while key rotate waited for
// the new key keeps its access.
func TestGitHubAppKeyRotateKeepsARepositorySelectedWhileItWaited(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])
	secret := githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected", Repos: []int64{201}}
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, secret)

	proc := w.StartApp(t, "key", "rotate", "--owner", spec.AppOrg, "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting for the key's download"))
	secret.Repos = []int64{201, 202}
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, secret)

	download := filepath.Join(w.Downloads(), spec.OrgAppSlug+".2026-12-19.private-key.pem")
	if err := os.WriteFile(download, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	wantExit(t, proc.Wait(), 0)

	if v, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !slices.Contains(v.Repos, 202) {
		t.Errorf("secret is selected for %v", v.Repos)
	}
}

// A repository the record gives the new key, with no variable naming it,
// keeps it in the record.
func TestGitHubAppKeyRotateKeepsARecordedHolderOfTheNewKeyWithNoFingerprint(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	newFP := spec.Fingerprint(t, w.Keys[2])
	w.UserAppFileStore(t)
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", w.UserKeyFile(),
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true, Holders: []string{spec.UserRepo}},
		spec.KeyRecord{FP: newFP, Holders: []string{spec.UserSite}}))
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.Fake.DeleteRepoVariable(spec.UserSite, spec.VarFingerprint)

	wantExit(t, w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--no-browser", "--apply"), 0)

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == newFP && !slices.Contains(k.Holders, spec.UserSite) {
			t.Errorf("the new key's holders are %v", k.Holders)
		}
	}
}

// An organization's secret deleted while install waited stops it, with the
// repository's own secret left in place.
func TestGitHubAppInstallStopsWhenTheOrganizationsSecretGoesWhileItWaits(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file",
		w.WriteKey(t, "org.pem", w.Keys[1]), spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true}))
	w.Fake.SetRepoSecret(spec.OrgRepo, spec.SecretKey, "set by hand")

	proc := w.StartApp(t, "install", "--repo", spec.OrgRepo, "--key-source", "org", "--force", "--no-browser", "--apply")
	proc.WaitForStdout(t, regexpQuote("Required user action: install the app"))
	w.Fake.DeleteOrgSecret(spec.AppOrg, spec.SecretKey)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "was deleted while waiting")

	if _, ok := w.Fake.RepoSecret(spec.OrgRepo, spec.SecretKey); !ok {
		t.Error("deleted the repository's own secret")
	}
}

// A repository the record didn't list keeps its old key there when setting
// its new one fails.
func TestGitHubAppInstallRecordsTheOldKeyWhenSettingTheNewOneFails(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/tools/actions/secrets/" + spec.SecretKey,
		Times: 1, Status: http.StatusInternalServerError})

	wantExit(t, w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "record", "--force", "--apply"), 1)

	old := spec.Fingerprint(t, w.Keys[2])
	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == old && slices.Equal(k.Holders, []string{spec.UserRepo}) {
			return
		}
	}

	t.Errorf("record = %+v", w.Record(t))
}

// A holder only the scan found is recorded when no holder takes the new key.
func TestGitHubAppKeyRotateRecordsTheHoldersThatTookNoKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/tools/actions/secrets/" + spec.SecretKey,
		Times: 1, Status: http.StatusForbidden})

	wantExit(t, w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--no-browser", "--apply"), 1)

	if k := w.Record(t)[0].Keys[0]; !slices.Equal(k.Holders, []string{spec.UserRepo}) {
		t.Errorf("holders = %v", k.Holders)
	}
}

// A dry run goes on to the rest of the plan when a holder has no secret.
func TestGitHubAppKeyRotateDryRunGoesOnPastAHolderWithNoSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.DeleteOrgSecret(spec.AppOrg, spec.SecretKey)

	res := w.App(t, "key", "rotate", "--owner", spec.AppOrg, "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Nothing was changed")
}
