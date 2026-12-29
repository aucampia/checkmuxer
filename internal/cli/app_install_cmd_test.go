package cli_test

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// failGet fails every GET of path after the first after of them.
func failGet(w *spec.AppWorld, path string, status, after int) {
	w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: path, After: after, Times: 100, Status: status, Body: "broken read"})
}

// storeApp records the user's or the organization's app with key store
// store, holding keys.
func storeApp(t *testing.T, w *spec.AppWorld, owner, store, keyFile string, keys ...spec.KeyRecord) {
	t.Helper()

	if owner == spec.AppUser {
		w.WriteRecord(t, spec.AppRecord(owner, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, store, keyFile, keys...))

		return
	}

	w.WriteRecord(t, spec.AppRecord(owner, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, store, keyFile, keys...))
}

// cmdCase is a command run against a world, and what it should say.
type cmdCase struct {
	name string
	// setup makes the world, and returns more arguments.
	setup func(t *testing.T, w *spec.AppWorld) []string
	args  []string
	exit  int
	// stdout and stderr are what each has, and lacks what neither has.
	stdout, stderr, lacks []string
	// unchanged says GitHub is left as it was.
	unchanged bool
	check     func(t *testing.T, w *spec.AppWorld)
}

func runCmdCases(t *testing.T, cases []cmdCase) {
	t.Helper()

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			args := slices.Clone(tt.args)

			if tt.setup != nil {
				args = append(args, tt.setup(t, w)...)
			}

			res := w.App(t, args...)
			wantExit(t, res, tt.exit)
			wantContains(t, "stdout", res.Stdout, tt.stdout...)
			wantContains(t, "stderr", res.Stderr, tt.stderr...)
			wantLacks(t, "stdout", res.Stdout, tt.lacks...)
			wantLacks(t, "stderr", res.Stderr, tt.lacks...)

			if tt.unchanged {
				wantNoAppChanges(t, w)
			}

			if tt.check != nil {
				tt.check(t, w)
			}
		})
	}
}

func wantHolders(t *testing.T, w *spec.AppWorld, fp string, holders ...string) {
	t.Helper()

	var (
		got   []string
		found bool
	)

	for _, k := range w.Record(t)[0].Keys {
		if k.Fingerprint == fp {
			got, found = k.Holders, true
		}
	}

	if !found {
		t.Errorf("the record has no key %s", fp)
	}

	if !slices.Equal(got, holders) {
		t.Errorf("holders of %s = %v, want %v", fp, got, holders)
	}
}

// wantOrgCredsSelected checks that AppOrg's secret and slug variable are
// selected for OrgRepo.
func wantOrgCredsSelected(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	if sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok || !slices.Contains(sec.Repos, 201) {
		t.Errorf("the organization's secret is selected for %v", sec.Repos)
	}

	if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); !ok || !slices.Contains(v.Repos, 201) {
		t.Errorf("the organization's slug variable is selected for %v", v.Repos)
	}
}

func installRepo(repo string, more ...string) []string {
	return append([]string{"install", "--repo", repo, "--no-browser"}, more...)
}

func TestAppInstallRepoStopsOnWhatItCannotRead(t *testing.T) {
	t.Parallel()

	var cases []cmdCase

	for name, path := range map[string]string{
		"variables": "/repos/" + spec.UserRepo + "/actions/variables",
		"secret":    "/repos/" + spec.UserRepo + "/actions/secrets/" + spec.SecretKey,
	} {
		cases = append(cases, cmdCase{
			name: name,
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				failGet(w, path, http.StatusInternalServerError, 0)

				return nil
			},
			args: installRepo(spec.UserRepo, "--apply"), exit: 1,
			stderr: []string{"broken read"}, unchanged: true,
		})
	}

	cases = append(cases, cmdCase{
		name: "key file",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.UserAppFileStore(t)

			return []string{"--import-key-file", filepath.Join(w.Downloads(), "none.pem")}
		},
		args: installRepo(spec.UserRepo, "--apply"), exit: 1,
		stderr: []string{"none.pem"}, unchanged: true,
	}, cmdCase{
		name: "organization's secret without admin:org",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.OrgAppOrgStore(t)
			w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

			return nil
		},
		args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
		stderr: []string{"checking " + spec.AppOrg + "'s secret", "admin:org"}, unchanged: true,
	}, cmdCase{
		name: "organization's secret",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.OrgAppOrgStore(t)
			failGet(w, "/orgs/"+spec.AppOrg+"/actions/secrets/"+spec.SecretKey, http.StatusInternalServerError, 0)

			return nil
		},
		args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
		stderr: []string{"broken read"}, unchanged: true,
	})

	runCmdCases(t, cases)
}

func TestAppInstallRepoRefusesAKeySourceWithNoKey(t *testing.T) {
	t.Parallel()

	orgApp := func(store string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			storeApp(t, w, spec.AppOrg, store, "")

			return nil
		}
	}

	runCmdCases(t, []cmdCase{
		{
			name: "org for a personal account",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)

				return nil
			},
			args: installRepo(spec.UserRepo, "--key-source", "org", "--apply"), exit: 1,
			stderr: []string{"is for an organization's repository", "is a personal account"}, unchanged: true,
		},
		{
			name: "org with no secret", setup: orgApp("none"),
			args: installRepo(spec.OrgRepo, "--key-source", "org", "--apply"), exit: 1,
			stderr: []string{"--key-source org: " + spec.AppOrg + " has no " + spec.SecretKey}, unchanged: true,
		},
		{
			name: "record with key store org and no secret", setup: orgApp("org"),
			args: installRepo(spec.OrgRepo, "--key-source", "record", "--apply"), exit: 1,
			stderr: []string{"the App record has key store org, but " + spec.AppOrg + " has no"}, unchanged: true,
		},
		{
			name: "record with key store none", setup: orgApp("none"),
			args: installRepo(spec.OrgRepo, "--key-source", "record", "--apply"), exit: 1,
			stderr: []string{"keeps no key", "key store none"}, unchanged: true,
		},
		{
			name: "auto with no key anywhere", setup: orgApp("none"),
			args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
			stderr: []string{"no key source has a key for " + spec.OrgRepo}, unchanged: true,
		},
		{
			name: "record with a keyring that can't be reached", setup: orgApp("keyring"),
			args: installRepo(spec.OrgRepo, "--key-source", "record", "--apply"), exit: 1,
			stderr: []string{"keyring"}, unchanged: true,
		},
		{
			name: "auto with a keyring that can't be reached", setup: orgApp("keyring"),
			args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
			stderr: []string{"keyring"}, unchanged: true,
		},
		{
			name: "new with a keyring that can't be reached", setup: orgApp("keyring"),
			args:   installRepo(spec.OrgRepo, "--key-source", "new"),
			stdout: []string{"would wait for the key's download"}, stderr: []string{"keyring"}, unchanged: true,
		},
	})
}

func TestAppInstallRepoWithTheOrganizationsKeyStore(t *testing.T) {
	t.Parallel()

	orgStore := func(selection string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.OrgAppOrgStore(t)
			w.Fake.Install(spec.UserAppID, spec.AppOrg, "all")
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, selection, spec.OrgRepo)

			return nil
		}
	}

	runCmdCases(t, []cmdCase{
		{
			name: "record", setup: orgStore("selected"),
			args:   installRepo(spec.OrgRepo, "--key-source", "record"),
			stdout: []string{"Would install the app " + spec.OrgAppSlug, "would wait for Enter", "secrets/CHECKMUXER_APP_PRIVATE_KEY/repositories/201"}, unchanged: true,
		},
		{
			name: "installed on all repositories", setup: orgStore("all"),
			args:   installRepo(spec.OrgRepo, "--apply"),
			stderr: []string{"the installation is on all of " + spec.AppOrg + "'s repositories"},
			stdout: []string{"is installed on " + spec.OrgRepo + " already", "from source org"}, check: wantOrgCredsSelected,
		},
		{
			name: "installations that can't be listed",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgStore("all")(t, w)
				failGet(w, "/orgs/"+spec.AppOrg+"/installations", http.StatusInternalServerError, 0)

				return nil
			},
			args:   installRepo(spec.OrgRepo, "--verbose"),
			stderr: []string{"can't list " + spec.AppOrg + "'s installations", "broken read"},
			stdout: []string{"would wait for Enter"}, unchanged: true,
		},
		{
			name: "secret for private repositories and a public one",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "private"})

				return nil
			},
			args: installRepo(spec.OrgSite, "--apply"), exit: 1,
			stderr: []string{"visible to private repositories, which leaves out " + spec.OrgSite}, unchanged: true,
		},
		{
			name: "variable for private repositories and a public one",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.SetOrgVariable(spec.AppOrg, spec.VarSlug, githubfake.OrgItem{Value: spec.OrgAppSlug, Visibility: "private"})

				return nil
			},
			args: installRepo(spec.OrgSite, "--apply"), exit: 1,
			stderr: []string{"variable " + spec.VarSlug + " is visible to private repositories, which leaves out " + spec.OrgSite}, unchanged: true,
		},
		{
			name: "visible to it already",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgStore("all")(t, w)
				w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "private"})

				for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
					w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "all"})
				}

				return nil
			},
			args:   installRepo(spec.OrgRepo, "--apply"),
			stdout: []string{spec.AppOrg + "'s secret and variables are visible to " + spec.OrgRepo + " already."}, unchanged: true,
		},
		{
			name: "forced over the repository's own secret",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgStore("all")(t, w)
				w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])

				return nil
			},
			args: installRepo(spec.OrgRepo, "--key-source", "org", "--force", "--apply"),
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if _, ok := w.Fake.RepoSecret(spec.OrgRepo, spec.SecretKey); ok || len(w.Fake.RepoVariables(spec.OrgRepo)) != 0 {
					t.Error("the repository still has its own credentials")
				}

				wantOrgCredsSelected(t, w)
			},
		},
		{
			name: "secret deleted while waiting",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgStore("all")(t, w)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/secrets/"+spec.SecretKey, http.StatusNotFound, 1)

				return nil
			},
			args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
			stderr: []string{"was deleted while waiting for the install"}, unchanged: true,
		},
		{
			name: "secret unreadable after waiting",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				orgStore("all")(t, w)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/secrets/"+spec.SecretKey, http.StatusInternalServerError, 1)

				return nil
			},
			args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
			stderr: []string{"broken read"}, unchanged: true,
		},
	})
}

func TestAppInstallRepoWithItsOwnSecret(t *testing.T) {
	t.Parallel()

	secretOnly := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[0].KeyPEM)
	}

	runCmdCases(t, []cmdCase{
		{
			name: "kept, with nothing saying its key",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				secretOnly(t, w)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

				return nil
			},
			args:   installRepo(spec.UserRepo, "--key-source", "repo", "--apply"),
			stdout: []string{"from source repo"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				keys := w.Record(t)[0].Keys
				if len(keys) != 1 || keys[0].Fingerprint != spec.Fingerprint(t, w.Keys[0]) || len(keys[0].Holders) != 0 {
					t.Errorf("keys = %+v", keys)
				}

				if slug, _ := w.Fake.RepoVariable(spec.UserRepo, spec.VarSlug); slug != spec.UserAppSlug {
					t.Errorf("the slug variable = %q", slug)
				}

				if sec, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); sec != w.Keys[0].KeyPEM {
					t.Error("the repository's secret was written over")
				}
			},
		},
		{
			name: "maybe installed, with no key to check",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "")
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

				return nil
			},
			args: installRepo(spec.UserRepo, "--apply"), exit: 1,
			stderr: []string{"from a terminal", "it can't check the installation itself"}, unchanged: true,
		},
		{
			name: "not written over by a new key",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				secretOnly(t, w)

				return nil
			},
			args: installRepo(spec.UserRepo, "--key-source", "new", "--apply"), exit: 1,
			stderr: []string{"has its own " + spec.SecretKey, "give --force to write over it"}, unchanged: true,
		},
	})
}

func TestAppInstallRepoChecksTheInstallation(t *testing.T) {
	t.Parallel()

	installation := "/repos/" + spec.UserRepo + "/installation"

	runCmdCases(t, []cmdCase{
		{
			name: "a key for the secret that GitHub refuses",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				failGet(w, installation, http.StatusUnauthorized, 0)

				return nil
			},
			args: installRepo(spec.UserRepo, "--apply"), exit: 1,
			stderr: []string{"which would go in " + spec.UserRepo + "'s secret, doesn't work as the app"}, unchanged: true,
		},
		{
			name: "a stored key that only checks it",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
				failGet(w, installation, http.StatusUnauthorized, 0)

				return nil
			},
			args:   installRepo(spec.UserRepo),
			stderr: []string{"can't check the installation as the app"},
			stdout: []string{"Would install the app", "would wait for Enter"}, lacks: []string{"checking as the app"}, unchanged: true,
		},
		{
			name: "a key file still on disk when the wait fails",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "")
				failGet(w, installation, http.StatusInternalServerError, 1)

				path := w.WriteKey(t, "new.pem", w.Keys[0])
				t.Cleanup(func() {
					if _, err := os.Stat(path); err != nil {
						t.Errorf("the key file: %v", err)
					}
				})

				return []string{"--import-key-file", path}
			},
			args: installRepo(spec.UserRepo, "--apply"), exit: 1,
			stderr: []string{"waiting for the installation", "new.pem) is still on disk"}, unchanged: true,
		},
	})
}

func TestAppInstallOfADeletedAppNotInTheRecord(t *testing.T) {
	t.Parallel()

	runCmdCases(t, []cmdCase{
		{
			name: "organization's",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
					w.Fake.SetRepoVariable(spec.OrgRepo, name, v)
				}

				w.Fake.DeleteApp(spec.OrgAppID)

				return []string{"--import-key-file", w.WriteKey(t, "org.pem", w.Keys[1])}
			},
			args: installRepo(spec.OrgRepo, "--apply"), exit: 1,
			stderr: []string{"is deleted on GitHub", "create --owner " + spec.AppOrg + " --apply"}, unchanged: true,
		},
	})
}

func TestAppInstallOrgRefuses(t *testing.T) {
	t.Parallel()

	install := func(more ...string) []string {
		return append([]string{"install", "--org", spec.AppOrg, "--no-browser", "--apply"}, more...)
	}
	orgFP := func(t *testing.T, w *spec.AppWorld) string { t.Helper(); return spec.Fingerprint(t, w.Keys[1]) }
	app := func(store string, keys func(t *testing.T, w *spec.AppWorld) []spec.KeyRecord) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()

			var k []spec.KeyRecord
			if keys != nil {
				k = keys(t, w)
			}

			storeApp(t, w, spec.AppOrg, store, "", k...)

			return nil
		}
	}
	// secret gives the organization a secret with no fingerprint variable.
	secret := func(store, visibility string, keys func(t *testing.T, w *spec.AppWorld) []spec.KeyRecord) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			app(store, keys)(t, w)
			w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: visibility})

			return nil
		}
	}
	held := func(t *testing.T, w *spec.AppWorld) []spec.KeyRecord {
		t.Helper()

		return []spec.KeyRecord{{FP: orgFP(t, w), Holders: []string{spec.AppOrg}}}
	}

	runCmdCases(t, []cmdCase{
		{
			name: "without admin:org",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

				return nil
			},
			args: install(), exit: 1, stderr: []string{"--org", "admin:org"}, unchanged: true,
		},
		{
			name: "a record that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.WriteRecord(t, "apps: {")

				return nil
			},
			args: install(), exit: 1, stderr: []string{"apps.yaml"}, unchanged: true,
		},
		{
			name: "a key file that isn't there", setup: app("none", nil),
			args: install("--import-key-file", "/nonexistent/none.pem"), exit: 1,
			stderr: []string{"none.pem"}, unchanged: true,
		},
		{
			name: "no app", args: install(), exit: 1,
			stderr: []string{"create --owner " + spec.AppOrg}, unchanged: true,
		},
		{
			name: "variables that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				app("none", nil)(t, w)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/variables", http.StatusInternalServerError, 0)

				return nil
			},
			args: install(), exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "a secret that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				app("none", nil)(t, w)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/secrets/"+spec.SecretKey, http.StatusInternalServerError, 0)

				return nil
			},
			args: install(), exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "no key source", setup: app("none", nil), args: install(), exit: 1,
			stderr: []string{"no key source has a key for " + spec.AppOrg}, unchanged: true,
		},
		{
			name: "org with no secret", setup: app("org", nil), args: install("--key-source", "org"), exit: 1,
			stderr: []string{"--key-source org: " + spec.AppOrg + " has no " + spec.SecretKey}, unchanged: true,
		},
		{
			name: "record with no store", setup: app("none", nil), args: install("--key-source", "record"), exit: 1,
			stderr: []string{"keeps no key", "key store none"}, unchanged: true,
		},
		{
			name: "a secret whose key isn't named, kept by the organization", setup: secret("org", "selected", held),
			args: install(), exit: 1,
			stderr: []string{"has no " + spec.VarFingerprint, "give --key-source org to keep the secret as it is"}, unchanged: true,
		},
		{
			name: "a secret whose key isn't named or stored", setup: secret("none", "selected", held),
			args: install(), exit: 1,
			stderr: []string{"which isn't the stored one: give --import-key-file with it"}, unchanged: true,
		},
		{
			name: "a secret visible to private repositories", setup: secret("org", "private", nil),
			args: install("--key-source", "org"), exit: 1,
			stderr: []string{"visible to private repositories, and can't be made visible to all of them"}, unchanged: true,
		},
		{
			name: "record with the organization's secret", setup: secret("org", "selected", held),
			args:   []string{"install", "--org", spec.AppOrg, "--no-browser", "--key-source", "record"},
			stdout: []string{"Would install the app", "secrets/CHECKMUXER_APP_PRIVATE_KEY/repositories "}, unchanged: true,
		},
	})
}
