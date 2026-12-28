package cli_test

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func uninstall(flag, target string, more ...string) []string {
	return append([]string{"uninstall", flag, target, "--no-browser"}, more...)
}

func TestAppUninstallRepo(t *testing.T) {
	t.Parallel()

	installation := "/repos/" + spec.UserRepo + "/installation"
	// file records the user's app with store file, installed with
	// selection on repos, and its credentials in UserRepo.
	file := func(selection string, repos ...string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.UserAppFileStore(t, spec.UserRepo)
			repoCreds(t, w, spec.UserRepo)

			if selection != "" {
				w.Fake.Install(spec.UserAppID, spec.AppUser, selection, repos...)
			}

			return nil
		}
	}
	spoiled := func(path string, status int, then func(t *testing.T, w *spec.AppWorld) []string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			failGet(w, path, status, 0)

			return then(t, w)
		}
	}
	apply := uninstall("--repo", spec.UserRepo, "--apply")
	// removed checks that the repository's credentials are gone, and that
	// the app is still installed installs times.
	removed := func(installs int) func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) {
			t.Helper()

			if _, ok := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); ok {
				t.Error("the repository still has the secret")
			}

			if v := w.Fake.RepoVariables(spec.UserRepo); len(v) != 0 {
				t.Errorf("the repository still has the variables %v", v)
			}

			if in := w.Fake.Installations(); len(in) != installs {
				t.Errorf("installations = %v, want %d", in, installs)
			}
		}
	}

	runCmdCases(t, []cmdCase{
		{
			name: "its variables can't be read", setup: spoiled("/repos/"+spec.UserRepo+"/actions/variables", 500, file("")),
			args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "its secret can't be read", setup: spoiled("/repos/"+spec.UserRepo+"/actions/secrets/"+spec.SecretKey, 500, file("")),
			args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "the installation can't be read", setup: spoiled(installation, 500, file("selected", spec.UserRepo)),
			args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name:  "its installation's repositories can't be listed",
			setup: spoiled("/installation/repositories", 500, file("selected", spec.UserRepo)),
			args:  apply, exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "not installed", setup: file(""), args: apply, check: removed(0),
			stdout: []string{"The app " + spec.UserAppSlug + " isn't installed on " + spec.UserRepo},
		},
		{
			name: "installed on all repositories", setup: file("all"), args: apply, check: removed(1),
			stdout: []string{"uninstalling it by API would remove it from every one", "without " + spec.UserRepo},
		},
		{
			name: "one of several repositories", setup: file("selected", spec.UserRepo, spec.UserSite), args: apply, check: removed(1),
			stdout: []string{"remove " + spec.UserRepo + " from it there"},
		},
		{
			name: "the installation's only repository", setup: file("selected", spec.UserRepo), args: apply,
			check: removed(0),
		},
		{
			name: "of an app deleted on GitHub",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				keyFile := w.UserAppFileStore(t)
				storeApp(t, w, spec.AppUser, "file", keyFile,
					spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true},
					spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2]), Holders: []string{spec.UserRepo}})
				w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
				w.Fake.DeleteApp(spec.UserAppID)

				return nil
			},
			args: apply, stdout: []string{"is already gone on GitHub", "which went with the app"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if keys := w.Record(t)[0].Keys; len(keys) != 1 || keys[0].Fingerprint != spec.Fingerprint(t, w.Keys[0]) {
					t.Errorf("keys = %+v", keys)
				}

				if _, ok := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); ok || len(w.Fake.RepoVariables(spec.UserRepo)) != 0 {
					t.Error("the repository still has the credentials")
				}
			},
		},
		{
			name: "a secret with no fingerprint",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[0].KeyPEM)

				return nil
			},
			args: apply, stderr: []string{"so its key can't be traced"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if _, ok := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); ok {
					t.Error("the repository still has the secret")
				}
			},
		},
		{
			name: "no app found, in a dry run", args: uninstall("--repo", spec.UserRepo),
			stdout: []string{"Would uninstall the app (none found) from " + spec.UserRepo, "holds no credentials of the app"}, unchanged: true,
		},
	})
}

func TestAppUninstallRepoFromTheOrganization(t *testing.T) {
	t.Parallel()

	secret := "/orgs/" + spec.AppOrg + "/actions/secrets/" + spec.SecretKey
	apply := uninstall("--repo", spec.OrgRepo, "--apply")
	// store is the organization's app with store org, its secret and
	// variables with visibility.
	store := func(visibility string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.OrgAppOrgStore(t)
			w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: visibility, Repos: []int64{201}})

			for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
				w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: visibility, Repos: []int64{201}})
			}

			return nil
		}
	}
	spoiled := func(path string, after int) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			failGet(w, path, http.StatusInternalServerError, after)

			return store("selected")(t, w)
		}
	}
	stays := []string{"are visible to all its repositories, or all private ones, so they stay visible to " + spec.OrgRepo}

	runCmdCases(t, []cmdCase{
		{name: "secret unreadable", setup: spoiled(secret, 0), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "variables unreadable", setup: spoiled("/orgs/"+spec.AppOrg+"/actions/variables/"+spec.VarSlug, 0), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "secret's repositories unreadable", setup: spoiled(secret+"/repositories", 0), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "a variable's repositories unreadable", setup: spoiled("/orgs/"+spec.AppOrg+"/actions/variables/"+spec.VarSlug+"/repositories", 0), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "visible to all", setup: store("all"), args: apply, stderr: stays, unchanged: true},
		{name: "visible to private repositories", setup: store("private"), args: apply, stderr: stays, unchanged: true},
		{
			name: "visible to private repositories, from a public one", setup: store("private"),
			args: uninstall("--repo", spec.OrgSite, "--apply"), stdout: []string{spec.OrgSite + " holds no credentials"}, lacks: []string{"are visible to all its repositories"},
		},
		{
			name: "without admin:org, not installed",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				store("selected")(t, w)
				w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

				return nil
			},
			args: apply, unchanged: true,
		},
		{name: "not installed", setup: store("selected"), args: apply, stdout: []string{"The app " + spec.OrgAppSlug + " isn't installed in " + spec.AppOrg}, check: func(t *testing.T, w *spec.AppWorld) {
			t.Helper()

			if sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok || len(sec.Repos) != 0 {
				t.Errorf("the organization's secret is selected for %v", sec.Repos)
			}
		}},
		{
			name: "installations that can't be listed", setup: spoiled("/orgs/"+spec.AppOrg+"/installations", 0),
			args: apply, exit: 1, stderr: []string{"listing " + spec.AppOrg + "'s installations", "broken read"}, unchanged: true,
		},
		{
			name: "installed, with no key at hand",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				store("selected")(t, w)
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

				return nil
			},
			args: uninstall("--repo", spec.OrgRepo), stdout: []string{"would open the installation's settings"}, unchanged: true,
		},
	})
}

func TestAppUninstallOrg(t *testing.T) {
	t.Parallel()

	apply := uninstall("--org", spec.AppOrg, "--apply")
	orgVars := "/orgs/" + spec.AppOrg + "/actions/variables"
	file := func(spoil func(t *testing.T, w *spec.AppWorld)) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()

			keyFile := w.WriteKey(t, "org.pem", w.Keys[1])
			storeApp(t, w, spec.AppOrg, "file", keyFile, spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true})
			w.SetOrgCreds(t)
			spoil(t, w)

			return nil
		}
	}
	fail := func(path string, after int) func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		return func(_ *testing.T, w *spec.AppWorld) { failGet(w, path, http.StatusInternalServerError, after) }
	}
	installed := func(_ *testing.T, w *spec.AppWorld) { w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all") }
	orgStore := func(spoil func(t *testing.T, w *spec.AppWorld)) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.OrgAppOrgStore(t)
			spoil(t, w)

			return nil
		}
	}

	// removed checks that the organization's credentials are gone, and the
	// app's installation with them.
	removed := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()

		if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); ok {
			t.Error("the organization still has the secret")
		}

		if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); ok {
			t.Errorf("the organization still has the slug variable %q", v.Value)
		}

		if in := w.Fake.Installations(); len(in) != 0 {
			t.Errorf("installations = %v", in)
		}
	}

	runCmdCases(t, []cmdCase{
		{
			name: "without admin:org",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = "repo"

				return nil
			},
			args: apply, exit: 1, stderr: []string{"--org needs the admin:org scope"}, unchanged: true,
		},
		{name: "variables unreadable", setup: file(fail(orgVars, 0)), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "secret unreadable", setup: file(fail("/orgs/"+spec.AppOrg+"/actions/secrets/"+spec.SecretKey, 0)), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "installation unreadable", setup: file(fail("/orgs/"+spec.AppOrg+"/installation", 0)), args: apply, exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{
			name: "not installed, with the key at hand", setup: file(func(*testing.T, *spec.AppWorld) {}), args: apply,
			stdout: []string{"The app " + spec.OrgAppSlug + " isn't installed in " + spec.AppOrg}, check: removed,
		},
		{
			name: "repositories that can't be listed, with the key kept", setup: file(fail("/orgs/"+spec.AppOrg+"/repos", 0)), args: apply,
			stderr: []string{"can't look for repositories that keep credentials of their own"}, check: removed,
		},
		{
			name:  "repositories that can't be listed, with a key to settle",
			setup: orgStore(fail("/orgs/"+spec.AppOrg+"/repos", 0)),
			args:  apply, exit: 1, stderr: []string{"broken read"}, unchanged: true,
		},
		{
			name: "a rate limit listing repositories",
			setup: file(func(_ *testing.T, w *spec.AppWorld) {
				rateLimit(w, http.MethodGet, "/orgs/"+spec.AppOrg+"/repos")
			}),
			args: apply, exit: 1, stderr: []string{"rate limit"}, unchanged: true,
		},
		{
			name: "repositories with credentials of their own",
			setup: file(func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				installed(t, w)
				w.SetRepoCreds(t, spec.OrgRepo, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1])
				w.Fake.SetRepoVariable(spec.OrgSite, spec.VarSlug, spec.OrgAppSlug)
			}),
			args:   apply,
			stdout: []string{"keep credentials of their own", "uninstall --repo " + spec.OrgRepo + " --apply", "uninstall --repo " + spec.OrgSite + " --apply"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				removed(t, w)

				if _, ok := w.Fake.RepoSecret(spec.OrgRepo, spec.SecretKey); !ok || len(w.Fake.RepoVariables(spec.OrgRepo)) == 0 {
					t.Error("the repository lost its own credentials")
				}
			},
		},
		{
			name: "one that can't be read",
			setup: file(func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				installed(t, w)
				w.Unreadable(spec.OrgSite)
			}),
			args: apply, stderr: []string{"can't read " + spec.OrgSite, "which may keep credentials of the app"}, check: removed,
			lacks: []string{"keep credentials of their own"},
		},
		{
			name: "no key at hand, not installed", setup: orgStore(func(*testing.T, *spec.AppWorld) {}), args: apply,
			stdout: []string{"isn't installed in " + spec.AppOrg},
		},
		{
			name: "no key at hand, installed", setup: orgStore(installed), args: apply,
			stdout: []string{"uninstall it there", "keeps key store org"},
		},
		{
			name:  "no key at hand, installations unreadable",
			setup: orgStore(fail("/orgs/"+spec.AppOrg+"/installations", 0)),
			args:  apply, exit: 1, stderr: []string{"listing " + spec.AppOrg + "'s installations"}, unchanged: true,
		},
		{
			name:  "of an app deleted on GitHub",
			setup: file(func(_ *testing.T, w *spec.AppWorld) { w.Fake.DeleteApp(spec.OrgAppID) }),
			args:  apply, stdout: []string{"is already gone on GitHub"}, check: removed,
		},
		{
			name: "nothing to take away", args: apply,
			stdout: []string{spec.AppOrg + " holds no credentials of the app"}, unchanged: true,
		},
	})
}

func TestAppRefusesARepositoryOrAccountItCannotRead(t *testing.T) {
	t.Parallel()

	spoiled := func(path string) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			failGet(w, path, http.StatusInternalServerError, 0)

			return nil
		}
	}

	runCmdCases(t, []cmdCase{
		{name: "repository", setup: spoiled("/repos/" + spec.UserRepo), args: uninstall("--repo", spec.UserRepo), exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "no repository", args: uninstall("--repo", spec.AppUser+"/none"), exit: 1, stderr: []string{spec.AppUser + "/none doesn't exist"}, unchanged: true},
		{name: "account", setup: spoiled("/users/" + spec.AppOrg), args: uninstall("--org", spec.AppOrg), exit: 1, stderr: []string{"broken read"}, unchanged: true},
		{name: "no account", args: uninstall("--org", "nobody"), exit: 1, stderr: []string{"there is no account nobody"}, unchanged: true},
		{
			name: "a plan that isn't shown",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/orgs/" + spec.AppOrg, Times: 100, Status: http.StatusOK})

				return nil
			},
			args:   []string{"install", "--org", spec.AppOrg, "--no-browser"},
			stderr: []string{"can't read " + spec.AppOrg + "'s plan, which needs an owner"}, unchanged: true,
		},
	})
}

func TestAppUninstallOrgListsEveryRepositoryKeepingCredentials(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		set  func(w *spec.AppWorld)
	}{
		{name: "the secret alone", set: func(w *spec.AppWorld) { w.Fake.SetRepoSecret(spec.OrgSite, spec.SecretKey, w.Keys[1].KeyPEM) }},
		{name: "the app id alone", set: func(w *spec.AppWorld) {
			w.Fake.SetRepoVariable(spec.OrgSite, spec.VarID, strconv.FormatInt(spec.OrgAppID, 10))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.WriteRecord(t, spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", "",
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Holders: []string{spec.AppOrg, spec.OrgSite}}))
			// The organization has the secret alone too, and isn't listed.
			w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})
			c.set(w)

			res := w.App(t, "uninstall", "--org", spec.AppOrg, "--apply", "--no-browser")
			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "uninstall --repo "+spec.OrgSite+" --apply")

			if strings.Contains(res.Stdout, "uninstall --repo "+spec.AppOrg+" ") {
				t.Errorf("stdout = %q, want no command for the organization", res.Stdout)
			}
		})
	}
}

func TestAppUninstallOrgListsRepositoriesWhenTheAppIsKnownInPart(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarClientID, githubfake.OrgItem{Value: spec.OrgAppClientID, Visibility: "all"})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarFingerprint, githubfake.OrgItem{Value: spec.Fingerprint(t, w.Keys[1]), Visibility: "all"})
	// Tied to the app by the organization's key alone.
	w.Fake.SetRepoVariable(spec.OrgRepo, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[1]))
	// Another app's, which nothing known of this one can show.
	w.Fake.SetRepoVariable(spec.OrgSite, spec.VarID, "999")
	w.Fake.SetRepoVariable(spec.OrgSite, spec.VarSlug, "other")

	res := w.App(t, "uninstall", "--org", spec.AppOrg, "--apply", "--no-browser")
	wantExit(t, res, 0)

	own, untied, _ := strings.Cut(res.Stdout, "Check these first")
	wantContains(t, "the tied ones", own, "uninstall --repo "+spec.OrgRepo+" --apply")
	wantContains(t, "the untied ones", untied, "uninstall --repo "+spec.OrgSite+" --apply")

	if strings.Contains(own, "uninstall --repo "+spec.OrgSite+" ") {
		t.Errorf("stdout = %q, want %s only among the untied", res.Stdout, spec.OrgSite)
	}
}
