package spec_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// sweepWorld is a world a command is swept from: one that starts out of
// step, or the clean one, which sets up nothing more.
type sweepWorld struct {
	name  string
	setUp func(t *testing.T, w *spec.AppWorld)
}

var cleanWorld = sweepWorld{name: "clean", setUp: func(*testing.T, *spec.AppWorld) {}}

// The worlds that start out of step, as PR #11's reviews found them.

func orgVarMissing(name string) sweepWorld {
	return sweepWorld{name: spec.AppOrg + " lacks " + name, setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()

		if _, ok := w.Fake.OrgVariable(spec.AppOrg, name); !ok {
			t.Fatalf("%s has no %s to take away", spec.AppOrg, name)
		}

		w.Fake.DeleteOrgVariable(spec.AppOrg, name)
	}}
}

// leftoverVars gives repo app's variables without its secret.
func leftoverVars(repo string, app spec.AppIdentity, key int) sweepWorld {
	return sweepWorld{name: repo + " has variables without the secret", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()

		for name, v := range spec.AppVarValues(t, app.ID, app.Slug, app.ClientID, w.Keys[key]) {
			w.Fake.SetRepoVariable(repo, name, v)
		}
	}}
}

// otherAppsCreds gives repo another app's credentials.
func otherAppsCreds(repo string) sweepWorld {
	return sweepWorld{name: repo + " holds another app's credentials", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.SetRepoCreds(t, repo, 9, "checkmuxer-other", "Iv23other", w.Keys[3])
	}}
}

// storedKeyRefused puts a key GitHub refuses, not the app's, in the key
// store.
var storedKeyRefused = sweepWorld{name: "the stored key is refused", setUp: func(t *testing.T, w *spec.AppWorld) {
	t.Helper()
	writeStoredKey(t, w, w.Keys[3].KeyPEM)
}}

// storedKeyUnreadable puts what isn't a key in the key store.
var storedKeyUnreadable = sweepWorld{name: "the stored key is unreadable", setUp: func(t *testing.T, w *spec.AppWorld) {
	t.Helper()
	writeStoredKey(t, w, "not a key\n")
}}

// keyFileTaken puts another key where owner's next key file goes.
func keyFileTaken(owner string) sweepWorld {
	return sweepWorld{name: "the keys directory has " + owner + "'s key file", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()

		path := filepath.Join(w.DataDir(), "keys", spec.AppHost, owner+".private-key.pem")
		if err := os.WriteFile(path, []byte(w.Keys[2].KeyPEM), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
}

func writeStoredKey(t *testing.T, w *spec.AppWorld, content string) {
	t.Helper()

	path := ""

	for _, a := range w.Record(t) {
		if a.KeyFile != "" {
			path = a.KeyFile
		}
	}

	if path == "" {
		t.Fatal("no app is recorded with a key file")
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sweepCommand is a command, the worlds it is swept from, and how to set
// up the world each starts from.
type sweepCommand struct {
	name    string
	setUp   func(t *testing.T, w *spec.AppWorld) []string
	worlds  []sweepWorld
	app     spec.AppIdentity
	given   []string
	reg     string
	forgets bool
	// refuses are the names of the worlds the command refuses, exiting 1
	// without a fault.
	refuses []string
}

func (sc sweepCommand) cases() []spec.SweepCase {
	out := make([]spec.SweepCase, 0, len(sc.worlds))

	for _, world := range sc.worlds {
		out = append(out, spec.SweepCase{
			Name: sc.name + ", " + world.name, Registers: sc.reg, App: sc.app, Given: sc.given, Forgets: sc.forgets,
			Exit: exitIf(slices.Contains(sc.refuses, world.name)),
			Setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()

				args := sc.setUp(t, w)
				world.setUp(t, w)

				return args
			},
		})
	}

	return out
}

func exitIf(refuses bool) int {
	if refuses {
		return 1
	}

	return 0
}

// sweepCommands are the commands the sweep runs, as "The fault sweep" in
// the robustness plan lists them. Each command's operator steps, installing
// or deleting the app in the browser, are done before it starts, so it
// doesn't wait for them.
func sweepCommands() []sweepCommand {
	return []sweepCommand{
		{
			name: "install --repo on a personal repository, key store file",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

				return []string{"install", "--repo", spec.UserRepo, "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, repoCredsWithout(spec.UserRepo, spec.UserApp, 0, spec.VarID),
				leftoverVars(spec.UserRepo, spec.UserApp, 2), otherAppsCreds(spec.UserSite),
				storedKeyRefused, storedKeyUnreadable,
			},
			app: spec.UserApp, given: []string{spec.UserRepo},
			refuses: []string{storedKeyRefused.name, storedKeyUnreadable.name},
		},
		{
			name: "install --repo on an organization's repository, key source org, --force",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				// On all repositories, since without a key at hand it
				// can't check a selection without a terminal.
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

				return []string{"install", "--repo", spec.OrgRepo, "--key-source", "org", "--force", "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, orgVarMissing(spec.VarID), orgVarMissing(spec.VarClientID), otherAppsCreds(spec.OrgSite),
			},
			app: spec.OrgApp, given: []string{spec.OrgRepo},
		},
		{
			name: "install --org, key store file",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgAppFileStore(t, w)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

				return []string{"install", "--org", spec.AppOrg, "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, otherAppsCreds(spec.OrgSite), storedKeyRefused, storedKeyUnreadable,
			},
			app: spec.OrgApp, given: []string{spec.OrgRepo, spec.OrgSite},
			refuses: []string{storedKeyRefused.name, storedKeyUnreadable.name},
		},
		{
			name: "uninstall --repo on an organization's repository with its own and the organization's credentials",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)
				w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

				return []string{"uninstall", "--repo", spec.OrgRepo, "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, repoCredsWithout(spec.OrgRepo, spec.OrgApp, 1, spec.VarID),
				leftoverVars(spec.OrgRepo, spec.OrgApp, 1), otherAppsCreds(spec.OrgSite),
			},
			app: spec.OrgApp,
		},
		{
			name: "uninstall --org",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201, 202)

				return []string{"uninstall", "--org", spec.AppOrg, "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, orgVarMissing(spec.VarClientID), otherAppsCreds(spec.OrgSite)},
			app:    spec.OrgApp,
		},
		{
			name: "key rotate with two holders, key store file",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
				w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

				return []string{"key", "rotate", "--key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, repoCredsWithout(spec.UserSite, spec.UserApp, 0, spec.VarClientID),
				storedKeyRefused, storedKeyUnreadable,
			},
			app: spec.UserApp, given: []string{spec.UserRepo, spec.UserSite},
		},
		{
			name: "delete --remove-credentials",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserSite)
				w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
				w.Fake.DeleteApp(spec.UserAppID)

				return []string{"delete", "--remove-credentials", "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, repoCredsWithout(spec.UserSite, spec.UserApp, 0, spec.VarID),
				otherAppsCreds(spec.UserRepo), storedKeyRefused, storedKeyUnreadable,
			},
			app: spec.UserApp, forgets: true,
			refuses: []string{storedKeyUnreadable.name},
		},
		{
			name: "create --key-store org",
			reg:  "Organization",
			setUp: func(*testing.T, *spec.AppWorld) []string {
				return []string{"create", "--owner", spec.AppOrg, "--key-store", "org", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, keyFileTaken(spec.AppOrg), otherAppsCreds(spec.OrgSite)},
			app:    spec.NewApp(spec.AppOrg),
		},
		{
			name: "setup --repo, key store none",
			reg:  "User",
			setUp: func(_ *testing.T, w *spec.AppWorld) []string {
				w.Fake.Install(spec.NewAppID, spec.AppUser, "selected", spec.UserRepo)

				return []string{"setup", "--repo", spec.UserRepo, "--key-store", "none", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, keyFileTaken(spec.AppUser), otherAppsCreds(spec.UserSite)},
			app:    spec.NewApp(spec.AppUser), given: []string{spec.UserRepo},
		},
	}
}

// repoCredsWithout gives repo app's credentials with key, but for the
// variable name.
func repoCredsWithout(repo string, app spec.AppIdentity, key int, name string) sweepWorld {
	return sweepWorld{name: repo + " lacks " + name, setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.SetRepoCreds(t, repo, app.ID, app.Slug, app.ClientID, w.Keys[key])
		w.Fake.DeleteRepoVariable(repo, name)
	}}
}

// selectOrgCreds makes the organization's credentials visible to the
// repositories ids.
func selectOrgCreds(t *testing.T, w *spec.AppWorld, ids ...int64) {
	t.Helper()

	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	sec.Repos = ids
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, sec)

	for _, name := range spec.AppVars() {
		v, _ := w.Fake.OrgVariable(spec.AppOrg, name)
		v.Repos = ids
		w.Fake.SetOrgVariable(spec.AppOrg, name, v)
	}
}

// knownSweepFailures are the sweep's runs that break a rule, each by name
// and rule, with the bug, for the PRs that fix them; a fix takes its runs
// off.
var knownSweepFailures = knownFailures(
	knownFailure{
		bug: "create: a failure after the registration doesn't list what it did and what it didn't",
		runs: []string{
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, acme/web holds another app's credentials | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, acme/web holds another app's credentials | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, acme/web holds another app's credentials | read-only data/checkmuxer | B4",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, clean | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, clean | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, clean | read-only data/checkmuxer | B4",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, the keys directory has acme's key file | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #2 | B4",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #3 | B4",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #4 | B4",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables | B4",
			"create --key-store org, the keys directory has acme's key file | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B4",
			"create --key-store org, the keys directory has acme's key file | read-only data/checkmuxer | B4",
		},
	},
	knownFailure{
		bug: "create: run again after a failure past the registration, it refuses since the app is recorded, and names no command that finishes the job",
		runs: []string{
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, acme/web holds another app's credentials | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, acme/web holds another app's credentials | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, acme/web holds another app's credentials | read-only data/checkmuxer | B5",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, clean | 500 at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, clean | rate limit at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, clean | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, clean | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, clean | read-only data/checkmuxer | B5",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #2 | B5",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #3 | B5",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables #4 | B5",
			"create --key-store org, the keys directory has acme's key file | 500 at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, the keys directory has acme's key file | rate limit at POST /orgs/acme/actions/variables | B5",
			"create --key-store org, the keys directory has acme's key file | 500 at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, the keys directory has acme's key file | rate limit at PUT /orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"create --key-store org, the keys directory has acme's key file | read-only data/checkmuxer | B5",
		},
	},
	knownFailure{
		bug: "setup: when saving the App record fails after the registration, the install command it names can't find the app",
		runs: []string{
			"setup --repo, key store none, clean | read-only data/checkmuxer | B5",
			"setup --repo, key store none, octo-user/site holds another app's credentials | read-only data/checkmuxer | B5",
			"setup --repo, key store none, the keys directory has octo-user's key file | read-only data/checkmuxer | B5",
		},
	},
	knownFailure{
		bug: "install --repo and setup: after setting the fingerprint variable fails, install run again refuses the secret it set as the repository's own, without --force",
		runs: []string{
			"install --repo on a personal repository, key store file, clean | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"install --repo on a personal repository, key store file, clean | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"install --repo on a personal repository, key store file, octo-user/site holds another app's credentials | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"install --repo on a personal repository, key store file, octo-user/site holds another app's credentials | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, clean | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, clean | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, octo-user/site holds another app's credentials | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, octo-user/site holds another app's credentials | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, the keys directory has octo-user's key file | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"setup --repo, key store none, the keys directory has octo-user's key file | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
		},
	},
	knownFailure{
		bug: "install --repo: setting the fingerprint variable failing leaves a leftover one naming another key, and install run again takes the repository as set up with it",
		runs: []string{
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | 500 at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B5",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | 500 at POST /repos/octo-user/tools/actions/variables #4 | B7",
			"install --repo on a personal repository, key store file, octo-user/tools has variables without the secret | rate limit at POST /repos/octo-user/tools/actions/variables #4 | B7",
		},
	},
	knownFailure{
		bug: "install --org: after setting one of the organization's variables fails, install --org run again doesn't set the rest or record the organization as a holder",
		runs: []string{
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #2 | B5",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #2 | B5",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #2 | B7",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #2 | B7",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #3 | B5",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #3 | B5",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #3 | B7",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #3 | B7",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #4 | B5",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #4 | B5",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables #4 | B7",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables #4 | B7",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables | B5",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables | B5",
			"install --org, key store file, acme/web holds another app's credentials | 500 at POST /orgs/acme/actions/variables | B7",
			"install --org, key store file, acme/web holds another app's credentials | rate limit at POST /orgs/acme/actions/variables | B7",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #2 | B5",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #2 | B5",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #2 | B7",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #2 | B7",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #3 | B5",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #3 | B5",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #3 | B7",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #3 | B7",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #4 | B5",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #4 | B5",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables #4 | B7",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables #4 | B7",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables | B5",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables | B5",
			"install --org, key store file, clean | 500 at POST /orgs/acme/actions/variables | B7",
			"install --org, key store file, clean | rate limit at POST /orgs/acme/actions/variables | B7",
		},
	},
	knownFailure{
		bug: "install --org: when saving the App record fails, install --org run again doesn't record the organization as a holder",
		runs: []string{
			"install --org, key store file, acme/web holds another app's credentials | read-only data/checkmuxer | B5",
			"install --org, key store file, clean | read-only data/checkmuxer | B5",
		},
	},
	knownFailure{
		bug: "key rotate: giving a holder the new key or its fingerprint failing is a warning, and it exits 0 with the holder on the old key, or naming the old key",
		runs: []string{
			"key rotate with two holders, key store file, clean | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, clean | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, clean | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, clean | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, clean | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, clean | 500 at POST /repos/octo-user/site/actions/variables | B5",
			"key rotate with two holders, key store file, clean | 500 at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, clean | 500 at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, clean | rate limit at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, clean | 500 at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, clean | 500 at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, clean | 500 at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, clean | rate limit at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/site/actions/variables | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is refused | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, the stored key is refused | 500 at POST /repos/octo-user/site/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, the stored key is refused | 500 at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is refused | rate limit at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is refused | 500 at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is refused | rate limit at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at POST /repos/octo-user/site/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | rate limit at POST /repos/octo-user/tools/actions/variables | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | 500 at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | rate limit at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B5",
		},
	},
	knownFailure{
		bug: "key rotate: it deletes the new key's file before saving the App record, so when saving fails, running it again can't read the key",
		runs: []string{
			"key rotate with two holders, key store file, clean | read-only data/checkmuxer | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | read-only data/checkmuxer | B5",
			"key rotate with two holders, key store file, the stored key is refused | read-only data/checkmuxer | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | read-only data/checkmuxer | B5",
		},
	},
	knownFailure{
		bug: "key rotate: when storing the key or deleting its file fails, running it again records the new key without its holders",
		runs: []string{
			"key rotate with two holders, key store file, clean | read-only data/checkmuxer/keys/github.example | B5",
			"key rotate with two holders, key store file, clean | read-only given | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | read-only data/checkmuxer/keys/github.example | B5",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | read-only given | B5",
			"key rotate with two holders, key store file, the stored key is refused | read-only data/checkmuxer/keys/github.example | B5",
			"key rotate with two holders, key store file, the stored key is refused | read-only given | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | read-only data/checkmuxer/keys/github.example | B5",
			"key rotate with two holders, key store file, the stored key is unreadable | read-only given | B5",
		},
	},
	knownFailure{
		bug: "key rotate: it doesn't restore a holder's missing identity variable",
		runs: []string{
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PATCH /repos/octo-user/site/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PATCH /repos/octo-user/tools/actions/variables/CHECKMUXER_APP_KEY_FINGERPRINT | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at POST /repos/octo-user/site/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at POST /repos/octo-user/tools/actions/variables | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PUT /repos/octo-user/site/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | 500 at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | rate limit at PUT /repos/octo-user/tools/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | base | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | read-only data/checkmuxer/keys/github.example | B7",
			"key rotate with two holders, key store file, octo-user/site lacks CHECKMUXER_APP_CLIENT_ID | read-only given | B7",
		},
	},
)

// knownFailure is a bug, and the sweep's runs it makes break a rule, each
// as "CASE | FAULT | RULE".
type knownFailure struct {
	bug  string
	runs []string
}

// knownFailures are the runs of fs, each with its bugs.
func knownFailures(fs ...knownFailure) map[string]string {
	out := map[string]string{}

	for _, f := range fs {
		for _, run := range f.runs {
			if out[run] != "" {
				out[run] += "; "
			}

			out[run] += f.bug
		}
	}

	return out
}

// G2: each change of each command fails in turn, on GitHub and on this
// computer, from a clean world and from worlds that start out of step, and
// what is left keeps the rules of every `github app` command.
func TestGitHubAppFaultSweep(t *testing.T) {
	t.Parallel()

	var cases []spec.SweepCase
	for _, sc := range sweepCommands() {
		cases = append(cases, sc.cases()...)
	}

	spec.Sweep(t, cases, knownSweepFailures)
}
