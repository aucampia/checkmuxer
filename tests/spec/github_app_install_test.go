package spec_test

import (
	"errors"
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

// installTimeout is for an install that waits, polling, for the installation.
const installTimeout = 45 * time.Second

func TestGitHubAppInstallWithoutApplyChangesNothing(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	before := readFile(t, w.RecordPath())

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 0)

	fp := spec.Fingerprint(t, w.Keys[0])

	// B1: it says what it would do, naming the key by fingerprint only.
	wantContains(t, "stdout", res.Stdout,
		"would open the app's install page",
		"would run: GH_HOST=github.example gh api --method POST repos/octo-user/tools/actions/variables -f name=CHECKMUXER_APP_KEY_FINGERPRINT -f value="+fp,
		"would run: GH_HOST=github.example gh api --method PUT repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY "+
			"-f encrypted_value=<private key "+fp+", encrypted> -f key_id=<public-key-id>",
		"Nothing was changed")
	wantLacks(t, "stdout", res.Stdout, "PRIVATE KEY-----")
	wantNoChanges(t, w)

	if after := readFile(t, w.RecordPath()); after != before {
		t.Error("the App record changed")
	}

	if w.Opened(t) != nil {
		t.Errorf("opened the browser: %v", w.Opened(t))
	}

	if _, err := os.Stat(keyFile); err != nil {
		t.Error(err)
	}
}

func TestGitHubAppInstallReadsOnlyShowWithVerbose(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	quiet := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, quiet, 0)
	wantLacks(t, "stderr", quiet.Stderr+quiet.Stdout, "GET /repos/octo-user/tools", "GET /repos/octo-user/tools/installation")

	// B12: with -v, the reads and their output show too.
	loud := w.App(t, "install", "--repo", spec.UserRepo, "-v")
	wantExit(t, loud, 0)
	wantContains(t, "stderr", loud.Stderr, "GET /repos/octo-user/tools: 200", `"full_name":"octo-user/tools"`,
		"GET /repos/octo-user/tools/installation (signed as the app with "+spec.Fingerprint(t, w.Keys[0])+"): 404")
	// gh's token is never shown.
	wantLacks(t, "stderr", loud.Stderr+loud.Stdout, "gho_spec_stub")
}

func TestGitHubAppInstallWaitsForTheInstallationThenGivesTheRepositoryItsCredentials(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t)
	opts := w.Options()
	opts.Timeout = installTimeout

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "install", "--repo", spec.UserRepo, "--apply")
	proc.WaitForStdout(t, installMsg)

	// B3: no secret or variable is set before the app is installed.
	wantNoRepoCreds(t, w, spec.UserRepo)

	// The operator picks the repository alone on the install page.
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	res := proc.Wait()
	wantExit(t, res, 0)

	fp := spec.Fingerprint(t, w.Keys[0])

	wantContains(t, "stdout", res.Stdout, `with "Only select repositories" and octo-user/tools picked`, "The app is installed")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.WantUsableCreds(t, spec.UserApp, spec.UserRepo)
	w.WantRecorded(t, spec.UserApp)

	// The install page has the owner and the repository picked.
	if opened := w.Opened(t); len(opened) != 1 ||
		opened[0] != spec.AppServer+"/apps/"+spec.UserAppSlug+"/installations/new/permissions?suggested_target_id=10&repository_ids[]=101" {
		t.Errorf("opened %v", opened)
	}

	// B2: each change echoed as it runs, in order.
	var echoed []string

	for line := range strings.Lines(res.Stdout) {
		if cmd, ok := strings.CutPrefix(strings.TrimSpace(line), "$ "); ok {
			echoed = append(echoed, cmd)
		}
	}

	wantEchoed := []string{
		"GH_HOST=github.example gh api --method POST repos/octo-user/tools/actions/variables -f name=CHECKMUXER_APP_ID -f value=11",
		"GH_HOST=github.example gh api --method POST repos/octo-user/tools/actions/variables -f name=CHECKMUXER_APP_CLIENT_ID -f value=Iv23octo",
		"GH_HOST=github.example gh api --method POST repos/octo-user/tools/actions/variables -f name=CHECKMUXER_APP_SLUG -f value=checkmuxer-octo",
		"GH_HOST=github.example gh api --method PUT repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY " +
			"-f encrypted_value=<private key " + fp + ", encrypted> -f key_id=<public-key-id>",
		"GH_HOST=github.example gh api --method POST repos/octo-user/tools/actions/variables -f name=CHECKMUXER_APP_KEY_FINGERPRINT -f value=" + fp,
	}
	if !slices.Equal(echoed, wantEchoed) {
		t.Errorf("echoed:\n%s\nwant:\n%s", strings.Join(echoed, "\n"), strings.Join(wantEchoed, "\n"))
	}

	// B4: the stored key stays.
	if _, err := os.Stat(keyFile); err != nil {
		t.Error(err)
	}

	// B9: the repository is recorded as a holder of the key.
	if apps := w.Record(t); len(apps) != 1 || !slices.Equal(apps[0].Keys[0].Holders, []string{spec.UserRepo}) {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallWarnsOfAnInstallationOnAllRepositories(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	opts := w.Options()
	opts.Timeout = installTimeout

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "install", "--repo", spec.UserRepo, "--apply")
	proc.WaitForStdout(t, installMsg)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")

	res := proc.Wait()
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "on all of octo-user's repositories", spec.AppServer+"/settings/installations/")
}

func TestGitHubAppInstallRecordsTheRepositoryAsAHolderOfTheKeyItHoldsAlready(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "repo", "--apply")
	wantExit(t, res, 0)

	fp2 := spec.Fingerprint(t, w.Keys[2])
	held := false

	for _, k := range w.Record(t)[0].Keys {
		held = held || (k.Fingerprint == fp2 && slices.Equal(k.Holders, []string{spec.UserRepo}))
	}

	if !held {
		t.Errorf("record = %+v", w.Record(t))
	}
}

func TestGitHubAppInstallWarnsOfAnInstallationOnAllRepositoriesThereAlready(t *testing.T) {
	t.Parallel()

	for _, setUp := range []bool{false, true} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.UserAppFileStore(t)
		w.Fake.Install(spec.UserAppID, spec.AppUser, "all")

		if setUp {
			w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
		}

		res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
		wantExit(t, res, 0)
		wantContains(t, "stderr", res.Stderr, "on all of octo-user's repositories", spec.AppServer+"/settings/installations/")
	}
}

func TestGitHubAppInstallDeletesAKeyFileOnceTheSecretHasIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	keyFile := w.WriteKey(t, "new.pem", w.Keys[2])
	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", keyFile, "--apply")
	wantExit(t, res, 0)

	fp := spec.Fingerprint(t, w.Keys[2])

	// The app is installed already, so the install page is skipped.
	wantContains(t, "stdout", res.Stdout, "installed on octo-user/tools already", "deleting the key file "+fp+" ("+keyFile+")")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Errorf("the key file is still there: %v", err)
	}

	if apps := w.Record(t); len(apps[0].Keys) != 1 || apps[0].Keys[0].Fingerprint != fp || apps[0].Keys[0].Stored {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallRefusesAKeyThatIsntTheApps(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	keyFile := w.WriteKey(t, "other.pem", w.Keys[1])
	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", keyFile, "--apply")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.Fingerprint(t, w.Keys[1]), "401")
	wantNoChanges(t, w)

	if _, err := os.Stat(keyFile); err != nil {
		t.Error("deleted a key it refused")
	}
}

func TestGitHubAppInstallKeepsTheRepositorysSecretWithoutForce(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	keyFile := w.WriteKey(t, "new.pem", w.Keys[0])

	// B15: the repository's own key would be written over.
	res := w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", keyFile, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.Fingerprint(t, w.Keys[2]), "--force")
	wantNoChanges(t, w)

	res = w.App(t, "install", "--repo", spec.UserRepo, "--import-key-file", keyFile, "--force", "--apply")
	wantExit(t, res, 0)
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
}

func TestGitHubAppInstallKeepsARepositoryThatIsSetUpAlready(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	// B14: auto takes the repository's own secret first.
	res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "set up already", spec.Fingerprint(t, w.Keys[2]))
	wantNoChanges(t, w)
}

func TestGitHubAppInstallMakesTheOrganizationsSecretVisible(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// B14: auto takes the organization's secret, the repository having none.
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "source org",
		"gh api --method PUT orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY/repositories/201\n")

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !slices.Equal(sec.Repos, []int64{201}) {
		t.Errorf("the secret is visible to %v", sec.Repos)
	}

	for _, name := range []string{"CHECKMUXER_APP_ID", "CHECKMUXER_APP_CLIENT_ID", "CHECKMUXER_APP_SLUG", "CHECKMUXER_APP_KEY_FINGERPRINT"} {
		if v, _ := w.Fake.OrgVariable(spec.AppOrg, name); !slices.Equal(v.Repos, []int64{201}) {
			t.Errorf("%s is visible to %v", name, v.Repos)
		}
	}

	wantNoRepoCreds(t, w, spec.OrgRepo)
}

func TestGitHubAppInstallFindsTheAppFromTheOrganizationsVariables(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.SetOrgCreds(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// B13: no App record, so the organization's variables name the app.
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Found the app checkmuxer-acme from acme's variables; recording it as key store org")

	if apps := w.Record(t); len(apps) != 1 || apps[0].Slug != spec.OrgAppSlug || apps[0].ID != spec.OrgAppID ||
		apps[0].ClientID != spec.OrgAppClientID || apps[0].KeyStore != "org" {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallFindsTheAppFromTheOrganizationsInstallations(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// B13: found with no key; B14: no source has one.
	res := w.App(t, "install", "--repo", spec.OrgRepo)
	wantExit(t, res, 1)
	wantContains(t, "stdout", res.Stdout, "Found the app checkmuxer-acme from acme's installations")
	wantContains(t, "stderr", res.Stderr, "--key-source new", "--import-key-file")
}

func TestGitHubAppInstallWithNoAppPrintsTheCreateCommand(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "install", "--repo", spec.OrgRepo)

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "github app create --owner acme"+w.Suggests()+"`", "--client-id", "--id")
}

func TestGitHubAppInstallStopsWhenThePlacesThatNameTheAppDisagree(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.SetRepoVariable(spec.UserRepo, "CHECKMUXER_APP_CLIENT_ID", "Iv23other")

	res := w.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "the App record: id 11, slug checkmuxer-octo, client id Iv23octo",
		"octo-user/tools's variables: client id Iv23other")
}

func TestGitHubAppInstallRefusesTheOrganizationsSecretOnGitHubFreeForAPrivateRepository(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.FreeOrg, "organization", 44, "checkmuxer-freeco", "Iv23free", "org", ""))

	// B24.
	res := w.App(t, "install", "--repo", spec.FreeRepo, "--key-source", "org")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "freeco is on GitHub Free", "--key-source record or new")
}

func TestGitHubAppInstallWithoutAKeyNeedsATerminal(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)

	// No key at hand to poll with, and no installation on all repositories.
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.AppServer+"/apps/"+spec.OrgAppSlug+"/installations/new/permissions?suggested_target_id=20&repository_ids[]=201",
		"with --installed, or from a terminal", "Stopped before changing anything")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallWithoutAKeyTakesTheOperatorsWordThatItIsInstalled(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--installed", "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "to be installed on "+spec.OrgRepo+", as --installed says, without checking")

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !slices.Contains(sec.Repos, 201) {
		t.Errorf("secret's repositories = %v, want %s among them", sec.Repos, spec.OrgRepo)
	}
}

func TestGitHubAppInstallDoesNotTakeInstalledOverTheOrganizationsInstallations(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--installed", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "--installed is left aside", "then run this again:", "Stopped before changing anything")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallReadsTheInstallationsWhenTheCheckAsTheAppFails(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	orgAppFileStore(t, w)
	w.SetOrgCreds(t)
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: "/repos/" + spec.OrgRepo + "/installation", Times: 1,
		Status: http.StatusInternalServerError, Body: "Internal Server Error",
	})

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "org", "--installed", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "can't check the installation as the app",
		"then run this again: it couldn't check the installation as the app")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallRefusesInstalledForAnOrganization(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)

	res := w.App(t, "install", "--org", spec.AppOrg, "--installed", "--apply")
	wantExit(t, res, 2)
	wantContains(t, "stderr", res.Stderr, "--installed is for one repository")
	wantNoChanges(t, w)
}

func TestGitHubAppInstallGeneratesANewKeyForOneRepository(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	opts := w.Options()
	opts.Timeout = installTimeout

	proc := spec.StartCheckmuxer(t, opts, "github", "app", "install", "--repo", spec.UserRepo, "--key-source", "new", "--apply")
	proc.WaitForStdout(t, regexpQuote("Waiting for the key's download"))

	// B16: the browser saves the key GitHub generates, readable by all.
	download := filepath.Join(w.Downloads(), spec.UserAppSlug+".2026-12-19.private-key.pem")
	if err := os.WriteFile(download, []byte(w.Keys[2].KeyPEM), 0o644); err != nil { //nolint:gosec // As the browser writes it.
		t.Fatal(err)
	}

	proc.WaitForStdout(t, installMsg)

	if _, err := os.Stat(download); !os.IsNotExist(err) {
		t.Errorf("the download is still there: %v", err)
	}

	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	res := proc.Wait()
	wantExit(t, res, 0)

	if opened := w.Opened(t); len(opened) < 1 || opened[0] != spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/key_pairs" {
		t.Errorf("opened %v", opened)
	}

	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	entries, err := os.ReadDir(filepath.Join(w.DataDir(), "keys", spec.AppHost))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	if len(entries) != 0 {
		t.Errorf("the key is still on disk: %v", entries)
	}

	if apps := w.Record(t); len(apps[0].Keys) != 1 || !slices.Equal(apps[0].Keys[0].Holders, []string{spec.UserRepo}) {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppInstallForAWholeOrganization(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	// B20: the organization's variables visible to all its repositories, and
	// its secret, whose value isn't at hand, to each of them.
	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)

	for _, name := range []string{"CHECKMUXER_APP_ID", "CHECKMUXER_APP_CLIENT_ID", "CHECKMUXER_APP_SLUG", "CHECKMUXER_APP_KEY_FINGERPRINT"} {
		if v, _ := w.Fake.OrgVariable(spec.AppOrg, name); v.Visibility != "all" {
			t.Errorf("%s = %+v", name, v)
		}
	}

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !slices.Equal(sec.Repos, []int64{201, 202}) {
		t.Errorf("the secret is visible to %v", sec.Repos)
	}

	w.WantUsableCreds(t, spec.OrgApp, spec.OrgRepo, spec.OrgSite)
	w.WantRecorded(t, spec.OrgApp)
	wantContains(t, "stderr", res.Stderr, "not to ones made later")
}

func TestGitHubAppInstallForAWholeOrganizationRefusesAPersonalAccount(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	for _, cmd := range []string{"install", "uninstall"} {
		res := w.App(t, cmd, "--org", spec.AppUser)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "--org octo-user is a personal account")
	}
}

func TestGitHubAppInstallForAWholeOrganizationOnGitHubFreeWarns(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.FreeOrg, "organization", 44, "checkmuxer-freeco", "Iv23free", "org", ""))
	w.Fake.SetOrgSecret(spec.FreeOrg, spec.SecretKey, orgItem("selected"))

	// B24: naming the repositories that won't get the credentials.
	res := w.App(t, "install", "--org", spec.FreeOrg)
	wantContains(t, "stderr", res.Stderr, "freeco is on GitHub Free", spec.FreeRepo)
	wantLacks(t, "stderr", res.Stderr, spec.FreeSite)
}

func TestGitHubAppInstallForAWholeOrganizationOpensTheInstallPageWithAllRepositoriesPicked(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)

	res := w.App(t, "install", "--org", spec.AppOrg)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, `acme as a whole, with "All repositories" picked`,
		spec.AppServer+"/apps/"+spec.OrgAppSlug+"/installations/new/permissions?suggested_target_id=20")
	wantLacks(t, "stdout", res.Stdout, "suggested_target_id=20&")
}

// B15: with nothing to install or to give, install still records the holder
// and warns of the installation.
func TestGitHubAppInstallWithNothingToDoEndsLikeAChange(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "is set up already")
	wantContains(t, "stderr", res.Stderr, "the installation is on all of "+spec.AppUser+"'s repositories")
	wantNoChanges(t, w)

	for _, p := range w.RecordProblems(t, spec.UserApp) {
		t.Error(p)
	}

	if k := w.Record(t)[0].Keys[0]; !slices.Equal(k.Holders, []string{spec.UserRepo}) {
		t.Errorf("holders = %v", k.Holders)
	}
}

// G7: install --org with the organization's secret there already records the
// organization as holding its key.
func TestGitHubAppInstallOrgRecordsTheKeyTheOrganizationHolds(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.OrgAppOrgStore(t)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)

	res := w.App(t, "install", "--org", spec.AppOrg, "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "the installation is on selected repositories only")

	fp := spec.Fingerprint(t, w.Keys[1])
	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == fp && slices.Equal(k.Holders, []string{spec.AppOrg}) {
			return
		}
	}

	t.Errorf("record = %+v", w.Record(t))
}
