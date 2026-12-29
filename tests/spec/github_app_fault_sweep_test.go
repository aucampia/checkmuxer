package spec_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// sweepWorld is a world a command is swept from: one that starts out of
// step, or the clean one, which sets up nothing more.
type sweepWorld struct {
	name     string
	opts     spec.WorldOptions
	unseen   spec.Unseen
	selected int64
	setUp    func(t *testing.T, w *spec.AppWorld)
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

// unseenRepo is a repository, holding the app's key, that a command may
// fail to see: added to owner's, and recorded as a holder.
// named is for one that can't be read, as spec.Unseen's Named.
func unseenRepo(owner string, app spec.AppIdentity, key int, unreadable, named bool) sweepWorld {
	repo := githubfake.Repo{Name: "vault", ID: unseenID, Visibility: "private", Unlisted: !unreadable}
	full := owner + "/" + repo.Name

	name := full + " is left out of the listing"
	if unreadable {
		name = full + " can't be read"
	}

	var opts spec.WorldOptions
	if owner == spec.AppOrg {
		opts.ExtraOrgRepos = []githubfake.Repo{repo}
	} else {
		opts.ExtraRepos = []githubfake.Repo{repo}
	}

	return sweepWorld{
		name: name, opts: opts, unseen: spec.Unseen{Repo: full, Unreadable: unreadable, Named: unreadable && named},
		setUp: func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.SetRepoCreds(t, full, app.ID, app.Slug, app.ClientID, w.Keys[key])
			w.RecordHolder(t, w.Keys[key], full)

			if unreadable {
				w.Unreadable(full)
			}
		},
	}
}

// hiddenRepo is unseenRepo, unlisted and answering 404, as GitHub does for a
// private repository the token can't see.
func hiddenRepo(owner string, app spec.AppIdentity, key int, named bool) sweepWorld {
	world := unseenRepo(owner, app, key, false, false)
	full, setUp := world.unseen.Repo, world.setUp

	world.name = full + " is hidden from the token"
	world.unseen = spec.Unseen{Repo: full, Unreadable: true, Hidden: true, Named: named}
	world.setUp = func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		setUp(t, w)
		w.Hide(full)
	}

	return world
}

// selectedUnlisted selects the organization's secret and variables for a
// repository its listing leaves out too.
var selectedUnlisted = sweepWorld{
	name: "the secret is selected for a repository the listing leaves out",
	opts: spec.WorldOptions{ExtraOrgRepos: []githubfake.Repo{
		{Name: "hidden", ID: unseenID, Visibility: "private", Unlisted: true},
	}},
	selected: unseenID,
	setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		alsoSelect(w, unseenID)
	},
}

const unseenID = 203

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

// orgCredsThere gives AppOrg an app's credentials with no App record, which
// a new app's key store org would write over.
var orgCredsThere = sweepWorld{name: spec.AppOrg + " holds an app's credentials", setUp: func(t *testing.T, w *spec.AppWorld) {
	t.Helper()
	w.SetOrgCreds(t)
}}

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

// installedOn installs app on account, on all its repositories or on those
// selected, in place of the installation the command starts with.
func installedOn(app spec.AppIdentity, account, selection string, repos ...string) sweepWorld {
	return sweepWorld{name: "the app is installed on " + selection + " repositories", setUp: func(_ *testing.T, w *spec.AppWorld) {
		w.Fake.Uninstall(app.ID)
		w.Fake.Install(app.ID, account, selection, repos...)
	}}
}

// setUpAlready gives repo app's credentials with key, which the App record
// doesn't say it holds, so install finds nothing to change.
func setUpAlready(repo string, app spec.AppIdentity, key int) sweepWorld {
	return sweepWorld{name: repo + " is set up already", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.SetRepoCreds(t, repo, app.ID, app.Slug, app.ClientID, w.Keys[key])
	}}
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
	waits   *spec.Wait
	// refuses are the names of the worlds the command refuses, exiting 1
	// without a fault.
	refuses []string
}

func (sc sweepCommand) cases() []spec.SweepCase {
	out := make([]spec.SweepCase, 0, len(sc.worlds))

	for _, world := range sc.worlds {
		out = append(out, spec.SweepCase{
			Name: sc.name + ", " + world.name, Command: sc.name, Registers: sc.reg, App: sc.app, Given: sc.given, Forgets: sc.forgets,
			Exit:  exitIf(slices.Contains(sc.refuses, world.name)),
			World: world.opts, Unseen: world.unseen, Selected: world.selected, Waits: sc.waits,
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
	return slices.Concat(cleanWorldCommands(), waitingCommands(), forgetKeyCommands(), storeNoneCommands())
}

func cleanWorldCommands() []sweepCommand {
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
				cleanWorld, installedOn(spec.UserApp, spec.AppUser, "all"), setUpAlready(spec.UserRepo, spec.UserApp, 0), repoCredsWithout(spec.UserRepo, spec.UserApp, 0, spec.VarID),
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
				cleanWorld, installedOn(spec.OrgApp, spec.AppOrg, "selected", spec.OrgRepo, spec.OrgSite), otherAppsCreds(spec.OrgSite), storedKeyRefused, storedKeyUnreadable,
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
				cleanWorld, repoCredsWithout(spec.OrgRepo, spec.OrgApp, 1, spec.VarID), unrecordedHolder(spec.OrgSite, spec.OrgApp, 1),
				leftoverVars(spec.OrgRepo, spec.OrgApp, 1), otherAppsCreds(spec.OrgSite),
				// The organization holds the key, whatever else does.
				unseenRepo(spec.AppOrg, spec.OrgApp, 1, true, false), hiddenRepo(spec.AppOrg, spec.OrgApp, 1, false), unseenRepo(spec.AppOrg, spec.OrgApp, 1, false, false),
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
			worlds: []sweepWorld{
				cleanWorld, installedOn(spec.OrgApp, spec.AppOrg, "selected", spec.OrgRepo, spec.OrgSite), orgVarMissing(spec.VarClientID), otherAppsCreds(spec.OrgSite), unrecordedHolder(spec.OrgSite, spec.OrgApp, 1),
				unseenRepo(spec.AppOrg, spec.OrgApp, 1, true, true), hiddenRepo(spec.AppOrg, spec.OrgApp, 1, true), unseenRepo(spec.AppOrg, spec.OrgApp, 1, false, true),
				selectedUnlisted,
			},
			app: spec.OrgApp,
		},
		{
			name: "install --org, key source org",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)

				return []string{"install", "--org", spec.AppOrg, "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, installedOn(spec.OrgApp, spec.AppOrg, "selected", spec.OrgRepo, spec.OrgSite), selectedUnlisted},
			app:    spec.OrgApp, given: []string{spec.OrgRepo, spec.OrgSite},
		},
		{
			name: "key rotate of an organization's secret",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)
				w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])

				return []string{"key", "rotate", "--owner", spec.AppOrg, "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3]), "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, selectedUnlisted, unrecordedHolder(spec.OrgSite, spec.OrgApp, 1),
				unseenRepo(spec.AppOrg, spec.OrgApp, 1, true, true), hiddenRepo(spec.AppOrg, spec.OrgApp, 1, true), unseenRepo(spec.AppOrg, spec.OrgApp, 1, false, true),
			},
			app: spec.OrgApp, given: []string{spec.OrgRepo},
		},
		{
			name: "key rotate with two holders, key store file",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
				w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

				return []string{"key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, repoCredsWithout(spec.UserSite, spec.UserApp, 0, spec.VarClientID),
				storedKeyRefused, storedKeyUnreadable,
				unseenRepo(spec.AppUser, spec.UserApp, 0, true, true), hiddenRepo(spec.AppUser, spec.UserApp, 0, true), unseenRepo(spec.AppUser, spec.UserApp, 0, false, true),
			},
			app: spec.UserApp, given: []string{spec.UserRepo, spec.UserSite},
			// B13: the key store holds what isn't the stored key, which
			// replacing it would lose.
			refuses: []string{storedKeyRefused.name, storedKeyUnreadable.name},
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
				cleanWorld, repoCredsWithout(spec.UserSite, spec.UserApp, 0, spec.VarID), unrecordedHolder(spec.UserRepo, spec.UserApp, 0),
				otherAppsCreds(spec.UserRepo), storedKeyRefused, storedKeyUnreadable,
				unseenRepo(spec.AppUser, spec.UserApp, 0, true, true), hiddenRepo(spec.AppUser, spec.UserApp, 0, true), unseenRepo(spec.AppUser, spec.UserApp, 0, false, true),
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
			worlds:  []sweepWorld{cleanWorld, keyFileTaken(spec.AppOrg), otherAppsCreds(spec.OrgSite), orgCredsThere},
			app:     spec.NewApp(spec.AppOrg),
			refuses: []string{orgCredsThere.name},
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
		{
			name: "setup --repo on an organization's repository, key store org",
			reg:  "Organization",
			setUp: func(_ *testing.T, w *spec.AppWorld) []string {
				w.Fake.Install(spec.NewAppID, spec.AppOrg, "selected", spec.OrgRepo)

				return []string{"setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--key-store", "org", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, otherAppsCreds(spec.OrgSite)},
			app:    spec.NewApp(spec.AppOrg), given: []string{spec.OrgRepo},
		},
	}
}

// orgCredsVisibleToAll makes the organization's credentials visible to all
// its repositories, so giving one to a repository changes no selection.
var orgCredsVisibleToAll = sweepWorld{name: "the credentials are visible to all repositories", setUp: func(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	sec.Visibility = "all"
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, sec)

	for _, name := range spec.AppVars() {
		v, _ := w.Fake.OrgVariable(spec.AppOrg, name)
		v.Visibility = "all"
		w.Fake.SetOrgVariable(spec.AppOrg, name, v)
	}
}}

// downloads waits for the key's download, and saves Keys[key] there as the
// browser does for app's slug.
func downloads(app spec.AppIdentity, key int) *spec.Wait {
	return &spec.Wait{For: regexp.MustCompile("Waiting for the key's download"), Then: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()

		path := filepath.Join(w.Downloads(), app.Slug+".2026-12-28.private-key.pem")
		if err := os.WriteFile(path, []byte(w.Keys[key].KeyPEM), 0o600); err != nil {
			t.Fatal(err)
		}
	}}
}

// installs waits for the app to be installed, and installs it on account's
// repositories, all or selected.
func installs(app spec.AppIdentity, account, selection string, repos ...string) *spec.Wait {
	return &spec.Wait{For: installMsg, Then: func(_ *testing.T, w *spec.AppWorld) {
		w.Fake.Install(app.ID, account, selection, repos...)
	}}
}

// waitingCommands wait for the operator, so GitHub can change meanwhile.
func waitingCommands() []sweepCommand {
	return []sweepCommand{
		{
			name: "install --repo, key source org, waiting for the install",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgAppFileStore(t, w)
				w.SetOrgCreds(t)
				// Selected for none, so the repository another user adds
				// meanwhile isn't the one the command adds.
				selectOrgCreds(t, w)

				return []string{"install", "--repo", spec.OrgRepo, "--key-source", "org", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, orgCredsVisibleToAll},
			app:    spec.OrgApp, given: []string{spec.OrgRepo},
			waits: installs(spec.OrgApp, spec.AppOrg, "selected", spec.OrgRepo),
		},
		{
			name: "install --org, key source org, waiting for the install",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgAppFileStore(t, w)
				w.SetOrgCreds(t)
				selectOrgCreds(t, w, 201)

				return []string{"install", "--org", spec.AppOrg, "--key-source", "org", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld},
			app:    spec.OrgApp, given: []string{spec.OrgRepo, spec.OrgSite},
			waits: installs(spec.OrgApp, spec.AppOrg, "all"),
		},
		{
			name: "key rotate of an organization's secret, waiting for the new key",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)
				w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])

				return []string{"key", "rotate", "--owner", spec.AppOrg, "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, unrecordedHolder(spec.OrgSite, spec.OrgApp, 1)},
			app:    spec.OrgApp, given: []string{spec.OrgRepo},
			waits: downloads(spec.OrgApp, 3),
		},
		{
			name: "install --repo, key source new",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

				return []string{"install", "--repo", spec.UserRepo, "--key-source", "new", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, keyFileTaken(spec.AppUser), otherAppsCreds(spec.UserSite)},
			app:    spec.UserApp, given: []string{spec.UserRepo},
			waits: downloads(spec.UserApp, 2),
		},
		{
			name: "install --org, key source new",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)
				w.Fake.AddAppKey(spec.OrgAppID, spec.PublicKeys(w.Keys[3])[0])

				return []string{"install", "--org", spec.AppOrg, "--key-source", "new", "--force", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld},
			app:    spec.OrgApp, given: []string{spec.OrgRepo, spec.OrgSite},
			waits: downloads(spec.OrgApp, 3),
		},
	}
}

// forgetKeyCommands run with --forget-key, which drops a key the record
// would otherwise track, so calling a held one orphaned loses track of it.
func forgetKeyCommands() []sweepCommand {
	return []sweepCommand{
		{
			name: "uninstall --repo --forget-key, key store none",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				userAppNoStore(t, w, spec.UserRepo)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)

				return []string{"uninstall", "--repo", spec.UserRepo, "--forget-key", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, unrecordedHolder(spec.UserSite, spec.UserApp, 0), secretOnlyHolder(spec.UserSite, spec.UserApp, 0),
				unseenRepo(spec.AppUser, spec.UserApp, 0, true, false), hiddenRepo(spec.AppUser, spec.UserApp, 0, false), unseenRepo(spec.AppUser, spec.UserApp, 0, false, false),
			},
			app: spec.UserApp,
		},
		{
			name: "uninstall --org --forget-key",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				selectOrgCreds(t, w, 201)

				return []string{"uninstall", "--org", spec.AppOrg, "--forget-key", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, unrecordedHolder(spec.OrgSite, spec.OrgApp, 1), secretOnlyHolder(spec.OrgSite, spec.OrgApp, 1)},
			app:    spec.OrgApp,
		},
		{
			name: "key rotate --forget-key, key store file",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

				return []string{"key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--forget-key", "--no-browser", "--apply"}
			},
			worlds: []sweepWorld{
				cleanWorld, unrecordedHolder(spec.UserSite, spec.UserApp, 0), secretOnlyHolder(spec.UserSite, spec.UserApp, 0),
				unseenRepo(spec.AppUser, spec.UserApp, 0, true, true), hiddenRepo(spec.AppUser, spec.UserApp, 0, true),
			},
			app: spec.UserApp, given: []string{spec.UserRepo},
		},
	}
}

// storeNoneCommands run on an app whose key no store keeps.
func storeNoneCommands() []sweepCommand {
	return []sweepCommand{
		{
			name: "install --repo --import-key-file, key store none",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				userAppNoStore(t, w)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

				return []string{"install", "--repo", spec.UserRepo, "--import-key-file", w.WriteKey(t, "key.pem", w.Keys[0]), "--installed", "--apply"}
			},
			worlds: []sweepWorld{cleanWorld, otherAppsCreds(spec.UserSite), repoCredsWithout(spec.UserRepo, spec.UserApp, 0, spec.VarID)},
			app:    spec.UserApp, given: []string{spec.UserRepo},
		},
		{
			name: "key rotate --key, key store none",
			setUp: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				userAppNoStore(t, w, spec.UserRepo)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo, spec.UserSite)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

				return []string{
					"key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[0]), "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]),
					"--no-browser", "--apply",
				}
			},
			worlds: []sweepWorld{cleanWorld, unrecordedHolder(spec.UserSite, spec.UserApp, 0), secretOnlyHolder(spec.UserSite, spec.UserApp, 0)},
			app:    spec.UserApp, given: []string{spec.UserRepo},
		},
	}
}

// userAppNoStore records the user's app with key store none, its key
// Keys[0] held by holders.
func userAppNoStore(t *testing.T, w *spec.AppWorld, holders ...string) {
	t.Helper()

	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Holders: holders}))
}

// unrecordedHolder gives repo app's credentials with key, which the App
// record doesn't list.
func unrecordedHolder(repo string, app spec.AppIdentity, key int) sweepWorld {
	return sweepWorld{name: repo + " holds a key the record doesn't list", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.SetRepoCreds(t, repo, app.ID, app.Slug, app.ClientID, w.Keys[key])
	}}
}

// secretOnlyHolder gives repo app's credentials with key, which the App
// record lists, but for the variable naming the key.
func secretOnlyHolder(repo string, app spec.AppIdentity, key int) sweepWorld {
	return sweepWorld{name: repo + " holds a key no variable names", setUp: func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.SetRepoCreds(t, repo, app.ID, app.Slug, app.ClientID, w.Keys[key])
		w.Fake.DeleteRepoVariable(repo, spec.VarFingerprint)
		w.RecordHolder(t, w.Keys[key], repo)
	}}
}

// alsoSelect makes the organization's credentials visible to the
// repository id too.
func alsoSelect(w *spec.AppWorld, id int64) {
	sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	sec.Repos = append(sec.Repos, id)
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, sec)

	for _, name := range spec.AppVars() {
		v, _ := w.Fake.OrgVariable(spec.AppOrg, name)
		v.Repos = append(v.Repos, id)
		w.Fake.SetOrgVariable(spec.AppOrg, name, v)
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
var knownSweepFailures = knownFailures()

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
// computer, on a second host, from a clean world and from those worlds that
// start out of step that spec.Sweep doesn't merge with another, and what is
// left keeps the rules of every `github app` command.
func TestGitHubAppFaultSweep(t *testing.T) {
	t.Parallel()

	var cases []spec.SweepCase
	for _, sc := range sweepCommands() {
		cases = append(cases, sc.cases()...)
	}

	spec.Sweep(t, cases, knownSweepFailures)
}
