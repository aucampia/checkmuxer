package cli_test

import (
	"errors"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// rateLimit is a secondary rate limit on every request under path.
func rateLimit(w *spec.AppWorld, method, path string) {
	w.Fake.Fail(githubfake.Failure{
		Method: method, PathPrefix: path, Times: math.MaxInt, Status: http.StatusForbidden,
		Header: map[string]string{"Retry-After": "60"}, Body: "You have exceeded a secondary rate limit.",
	})
}

// repoCreds gives each repo the user's app's credentials with Keys[0].
func repoCreds(t *testing.T, w *spec.AppWorld, repos ...string) {
	t.Helper()

	for _, repo := range repos {
		w.SetRepoCreds(t, repo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	}
}

func TestAppKeyListSaysWhoMayHoldAKey(t *testing.T) {
	t.Parallel()

	fp0 := func(t *testing.T, w *spec.AppWorld) string { t.Helper(); return spec.Fingerprint(t, w.Keys[0]) }
	list := []string{"key", "list"}

	runCmdCases(t, []cmdCase{
		{
			name: "no keys at all",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "")
				w.Unreadable(spec.UserSite)

				return nil
			},
			args: list, stdout: []string{"has no keys checkmuxer knows of"},
			stderr: []string{"can't read " + spec.UserSite}, unchanged: true,
		},
		{
			name: "held by one, maybe by another",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				repoCreds(t, w, spec.UserRepo)
				w.Unreadable(spec.UserSite)

				return nil
			},
			args:   list,
			stdout: []string{"held by " + spec.UserRepo + ", maybe by " + spec.UserSite + " (can't be read)"},
		},
		{
			name: "maybe held by one that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.UserSite}})
				w.Unreadable(spec.UserSite)

				return nil
			},
			args:   list,
			stdout: []string{"maybe held by " + spec.UserSite + " (can't be read)"}, lacks: []string{"orphaned", "dropping it"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				wantHolders(t, w, fp0(t, w), spec.UserSite)
			},
		},
		{
			name: "maybe held by one with no fingerprint",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.UserSite}})
				w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[0].KeyPEM)

				return nil
			},
			args:   list,
			stdout: []string{"maybe held by " + spec.UserSite + " (no " + spec.VarFingerprint + " there)"}, lacks: []string{"orphaned"},
		},
		{
			name: "held by one, maybe by one with no fingerprint",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.UserSite}})
				w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[0].KeyPEM)
				repoCreds(t, w, spec.UserRepo)

				return nil
			},
			args:   list,
			stdout: []string{"held by " + spec.UserRepo + ", maybe by " + spec.UserSite + " (no " + spec.VarFingerprint + " there)"},
		},
		{
			name: "a recorded holder that is gone",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.AppUser + "/gone", spec.AppOrg + "/api"}})

				return nil
			},
			args:   append(list, "--verbose"),
			stderr: []string{spec.AppUser + "/gone isn't there; left out"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				for _, r := range w.Fake.Requests() {
					if strings.HasPrefix(r.Path, "/repos/"+spec.AppOrg+"/") {
						t.Errorf("read another owner's holder: %s", r.Path)
					}
				}
			},
		},
		{
			name: "a secret that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.UserSite}})
				failGet(w, "/repos/"+spec.UserSite+"/actions/secrets/"+spec.SecretKey, http.StatusInternalServerError, 0)

				return nil
			},
			args:   list,
			stdout: []string{"maybe held by " + spec.UserSite + " (can't be read)"},
			stderr: []string{"broken read"},
		},
		{
			name: "a rate limit reading a secret",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: fp0(t, w), Holders: []string{spec.UserSite}})
				rateLimit(w, http.MethodGet, "/repos/"+spec.UserSite+"/actions/secrets/")
				t.Cleanup(func() { wantHolders(t, w, fp0(t, w), spec.UserSite) })

				return nil
			},
			args: list, exit: 1, stderr: []string{"rate limit"}, unchanged: true,
		},
		{
			name: "a rate limit reading variables",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				rateLimit(w, http.MethodGet, "/repos/"+spec.UserSite+"/actions/variables")
				t.Cleanup(func() { wantHolders(t, w, fp0(t, w)) })

				return nil
			},
			args: list, exit: 1, stderr: []string{"rate limit"}, unchanged: true,
		},
		{
			name: "another user's repositories",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.WriteRecord(t, spec.AppRecord("somebody", "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

				return nil
			},
			args: list, exit: 1,
			stderr: []string{"somebody's repositories can only be listed by somebody"}, unchanged: true,
		},
		{
			name: "organization variables needing admin:org",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				w.Fake.Fail(githubfake.Failure{
					Method: http.MethodGet, Path: "/orgs/" + spec.AppOrg + "/actions/variables", Times: 100,
					Status: http.StatusForbidden, Header: map[string]string{"X-OAuth-Scopes": "repo", "X-Accepted-OAuth-Scopes": "admin:org"}, Body: "no",
				})

				return nil
			},
			args: list, exit: 1, stderr: []string{"admin:org"}, unchanged: true,
		},
		{
			name: "organization variables that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/variables", http.StatusInternalServerError, 0)

				return nil
			},
			args: list, stdout: []string{"maybe held by " + spec.AppOrg + " (can't be read)"},
		},
	})
}

func TestAppKeyForgetRefuses(t *testing.T) {
	t.Parallel()

	forget := func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()

		return []string{"--fingerprint", spec.Fingerprint(t, w.Keys[0])}
	}
	// with records the user's app, its key held by UserSite, and spoils it.
	with := func(spoil func(t *testing.T, w *spec.AppWorld)) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Holders: []string{spec.UserSite}})
			spoil(t, w)
			t.Cleanup(func() { wantHolders(t, w, spec.Fingerprint(t, w.Keys[0]), spec.UserSite) })

			return forget(t, w)
		}
	}
	args := []string{"key", "forget", "--apply"}

	runCmdCases(t, []cmdCase{
		{
			name: "the stored key",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				t.Cleanup(func() { wantHolders(t, w, spec.Fingerprint(t, w.Keys[0])) })

				return forget(t, w)
			},
			args: args, exit: 1, unchanged: true, stderr: []string{"is the one in key store file; rotate it first"},
		},
		{
			name: "holders that can't be listed",
			setup: with(func(_ *testing.T, w *spec.AppWorld) {
				failGet(w, "/user/repos", http.StatusInternalServerError, 0)
			}),
			args: args, exit: 1, unchanged: true, stderr: []string{"broken read"},
		},
		{
			name: "a holder with no fingerprint",
			setup: with(func(_ *testing.T, w *spec.AppWorld) {
				w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[0].KeyPEM)
			}),
			args: args, exit: 1, unchanged: true, stderr: []string{"says " + spec.UserSite + " holds the key", "give it a key there first"},
		},
		{
			name:  "a holder that can't be read",
			setup: with(func(_ *testing.T, w *spec.AppWorld) { w.Unreadable(spec.UserSite) }),
			args:  args, exit: 1, unchanged: true, stderr: []string{"can't read " + spec.UserSite, "which may hold the key"},
		},
	})
}

func TestAppKeyRotateRefuses(t *testing.T) {
	t.Parallel()

	newKey := func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()

		return []string{"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2])}
	}
	app := func(owner, store string, keys ...spec.KeyRecord) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			storeApp(t, w, owner, store, "", keys...)

			return nil
		}
	}
	args := []string{"key", "rotate", "--apply", "--no-browser"}
	old := []string{"key", "rotate", "--apply", "--no-browser", "--fingerprint", "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}

	runCmdCases(t, []cmdCase{
		{name: "keyring with no stored key", setup: app(spec.AppUser, "keyring"), args: args, exit: 1, unchanged: true, stderr: []string{"no stored key", "give --fingerprint"}},
		{name: "no key store", setup: app(spec.AppUser, "none"), args: args, exit: 1, unchanged: true, stderr: []string{"keeps no key (key store none)"}},
		{name: "organization with no fingerprint", setup: app(spec.AppOrg, "org"), args: args, exit: 1, unchanged: true, stderr: []string{spec.AppOrg + " has no " + spec.VarFingerprint}},
		{
			name: "organization variables that can't be read",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.OrgAppOrgStore(t)
				failGet(w, "/orgs/"+spec.AppOrg+"/actions/variables", http.StatusInternalServerError, 0)

				return nil
			},
			args: args, exit: 1, unchanged: true, stderr: []string{"broken read"},
		},
		{name: "a key nothing holds", setup: app(spec.AppUser, "none"), args: old, exit: 1, unchanged: true, stderr: []string{"nothing holds the key SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}},
		{
			name: "an orphaned key", setup: app(spec.AppUser, "none", spec.KeyRecord{FP: "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Orphaned: true}),
			args: old, exit: 1, unchanged: true, stderr: []string{"is orphaned", "key forget --owner octo-user --fingerprint SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		},
		{
			name: "a key only an unreadable holder may hold",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "")
				w.Unreadable(spec.UserSite)

				return nil
			},
			args: old, exit: 1, unchanged: true, stderr: []string{"can't read " + spec.UserSite, "which may be all that holds the key"},
		},
		{
			name: "a holder with no fingerprint",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				storeApp(t, w, spec.AppUser, "none", "", spec.KeyRecord{FP: "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Holders: []string{spec.UserSite}})
				w.Fake.SetRepoSecret(spec.UserSite, spec.SecretKey, w.Keys[0].KeyPEM)

				return nil
			},
			args: old, exit: 1, unchanged: true, stderr: []string{"but no " + spec.VarFingerprint + " there names it"},
		},
		{
			name: "a store that holds another key",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				keyFile := w.UserAppFileStore(t)
				if err := os.WriteFile(keyFile, []byte(w.Keys[3].KeyPEM), 0o600); err != nil {
					t.Fatal(err)
				}

				return newKey(t, w)
			},
			args: args, exit: 1, unchanged: true, stderr: []string{"replacing it would lose it"},
		},
		{
			name: "a key file that isn't there",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)

				return []string{"--import-key-file", filepath.Join(w.Downloads(), "none.pem")}
			},
			args: args, exit: 1, unchanged: true, stderr: []string{"none.pem"},
		},
		{
			name: "holders that can't be listed",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)
				failGet(w, "/user/repos", http.StatusInternalServerError, 0)

				return nil
			},
			args: args, exit: 1, unchanged: true, stderr: []string{"broken read"},
		},
	})
}

// orgHolding gives AppOrg its app's credentials, with its secret selected
// for OrgRepo, and the app a second key, in a file.
func orgHolding(t *testing.T, w *spec.AppWorld) []string {
	t.Helper()
	w.OrgAppOrgStore(t)
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected", Repos: []int64{201}})
	w.Fake.AddAppKey(spec.OrgAppID, &w.Keys[3].Key.PublicKey)

	return []string{"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[3])}
}

func TestAppKeyRotateOfTheOrganizationsSecret(t *testing.T) {
	t.Parallel()

	args := []string{"key", "rotate", "--no-browser", "--apply"}
	secret := "/orgs/" + spec.AppOrg + "/actions/secrets/" + spec.SecretKey
	vars := "/orgs/" + spec.AppOrg + "/actions/variables"

	var cases []cmdCase

	for name, fail := range map[string]struct {
		path  string
		after int
	}{
		"secret":                        {secret, 0},
		"secret's repositories":         {secret + "/repositories", 0},
		"a variable's visibility":       {vars + "/" + spec.VarSlug, 0},
		"a variable's repositories":     {vars + "/" + spec.VarSlug + "/repositories", 0},
		"secret, with the key got":      {secret, 1},
		"secret's repositories, later":  {secret + "/repositories", 1},
		"a variable's repositories too": {vars + "/" + spec.VarID + "/repositories", 0},
	} {
		cases = append(cases, cmdCase{
			name: "unreadable " + name,
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				more := orgHolding(t, w)
				failGet(w, fail.path, http.StatusInternalServerError, fail.after)

				return more
			},
			args: args, exit: 1, stderr: []string{"broken"}, unchanged: true,
		})
	}

	cases = append(cases, cmdCase{
		name: "a secret deleted since it was recorded",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			more := orgHolding(t, w)
			w.Fake.DeleteOrgSecret(spec.AppOrg, spec.SecretKey)

			return more
		},
		args: args, exit: 1,
		stderr: []string{spec.AppOrg + " has no " + spec.SecretKey, "no holder took the new key"}, unchanged: true,
	}, cmdCase{
		name: "the fingerprint left naming the old key",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			more := orgHolding(t, w)
			failChange(w, http.MethodPatch, vars+"/"+spec.VarFingerprint, 0)

			return more
		},
		args: args, exit: 1,
		stderr: []string{"holds the new key", "still names the old key", "keep the new key's file", "Finish rotating the key with"},
		check: func(t *testing.T, w *spec.AppWorld) {
			t.Helper()

			if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Value != w.Keys[3].KeyPEM {
				t.Error("the organization's secret doesn't hold the new key")
			}
		},
	}, cmdCase{
		name: "a secret that can't be set",
		setup: func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			more := orgHolding(t, w)
			failChange(w, http.MethodPut, secret, 0)

			return more
		},
		args: args, exit: 1,
		stderr: []string{"keeps the old key", "no holder took the new key", "the new key is kept in"},
	})

	runCmdCases(t, cases)
}

func TestAppKeyRotateThatNotEveryHolderTakes(t *testing.T) {
	t.Parallel()

	args := []string{"key", "rotate", "--no-browser", "--apply"}
	// held is UserRepo and UserSite holding the stored key, and a new key.
	held := func(spoil func(t *testing.T, w *spec.AppWorld)) func(t *testing.T, w *spec.AppWorld) []string {
		t.Helper()
		return func(t *testing.T, w *spec.AppWorld) []string {
			t.Helper()
			w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
			repoCreds(t, w, spec.UserRepo, spec.UserSite)
			spoil(t, w)

			return []string{"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2])}
		}
	}
	secretOf := func(repo string) string { return "/repos/" + repo + "/actions/secrets/" }

	runCmdCases(t, []cmdCase{
		{
			name:  "one that can't be written",
			setup: held(func(_ *testing.T, w *spec.AppWorld) { failChange(w, http.MethodPut, secretOf(spec.UserSite), 0) }),
			args:  args, exit: 1,
			stderr: []string{spec.UserSite + " keeps the old key", "can't be written at all", "not every holder of the key"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[0]), spec.UserSite)
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[2]), spec.UserRepo)
			},
		},
		{
			name: "a rate limit part way",
			setup: held(func(_ *testing.T, w *spec.AppWorld) {
				rateLimit(w, http.MethodPut, secretOf(spec.UserSite))
				rateLimit(w, http.MethodPut, secretOf(spec.UserRepo))
			}),
			args: args, exit: 1, stderr: []string{"no holder took the new key"}, lacks: []string{"can't be written at all"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[0]), spec.UserRepo, spec.UserSite)
			},
		},
		{
			name:  "a rate limit after one took it",
			setup: held(func(_ *testing.T, w *spec.AppWorld) { rateLimit(w, http.MethodPut, secretOf(spec.UserRepo)) }),
			args:  args, exit: 1, stderr: []string{"not every holder of the key"}, lacks: []string{"can't be written at all"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if sec, _ := w.Fake.RepoSecret(spec.UserSite, spec.SecretKey); sec != w.Keys[2].KeyPEM {
					t.Error(spec.UserSite + " doesn't hold the new key")
				}

				wantHolders(t, w, spec.Fingerprint(t, w.Keys[0]), spec.UserRepo, spec.UserSite)
			},
		},
		{
			name: "one that can't be read, and one with no fingerprint",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
				w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[0].KeyPEM)
				w.Unreadable(spec.UserSite)

				return []string{"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2])}
			},
			args: args,
			stderr: []string{
				"says " + spec.UserRepo + " holds the key", "so it isn't given the new key",
				"can't read " + spec.UserSite, "it keeps it", "so it isn't orphaned",
			},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if sec, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); sec != w.Keys[0].KeyPEM {
					t.Error("the holder with no fingerprint was given the new key")
				}

				if stored, err := os.ReadFile(w.Record(t)[0].KeyFile); err != nil || string(stored) != w.Keys[2].KeyPEM {
					t.Errorf("the key store doesn't hold the new key: %v", err)
				}

				wantHolders(t, w, spec.Fingerprint(t, w.Keys[0]), spec.UserRepo, spec.UserSite)
			},
		},
		{
			name: "a dry run with no key file",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t, spec.UserRepo)
				repoCreds(t, w, spec.UserRepo)

				return nil
			},
			args:   []string{"key", "rotate", "--no-browser"},
			stdout: []string{"would wait for the key's download", "delete the new key's download"}, unchanged: true,
		},
		{
			name: "the old key given as the new one",
			setup: func(t *testing.T, w *spec.AppWorld) []string {
				t.Helper()
				w.UserAppFileStore(t)

				return []string{"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[0])}
			},
			args: args, exit: 1, stderr: []string{"is the old one"}, unchanged: true,
		},
	})
}

// A run after one that stopped before adding the variables that name the app
// adds them to the holders that have the new key.
func TestAppKeyRotateRestoresTheVariablesNamingTheApp(t *testing.T) {
	t.Parallel()

	for name, fail := range map[string]bool{"added": false, "not added": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
			repoCreds(t, w, spec.UserSite)
			w.Fake.SetRepoSecret(spec.UserRepo, spec.SecretKey, w.Keys[2].KeyPEM)
			w.Fake.SetRepoVariable(spec.UserRepo, spec.VarFingerprint, spec.Fingerprint(t, w.Keys[2]))

			if fail {
				failChange(w, http.MethodPost, "/repos/"+spec.UserRepo+"/actions/variables", 0)
			}

			res := w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply")

			if fail {
				wantExit(t, res, 1)
				wantContains(t, "stderr", res.Stderr, "adding a variable that names the app failed",
					spec.UserRepo+" still lacks a variable naming the app")

				return
			}

			wantExit(t, res, 0)

			if slug, _ := w.Fake.RepoVariable(spec.UserRepo, spec.VarSlug); slug != spec.UserAppSlug {
				t.Errorf("the slug variable = %q", slug)
			}
		})
	}
}

// With the old key dropped from the record already, a run again with
// --forget-key and the new key finishes the job.
func TestAppKeyRotateAgainAfterForgettingTheOldKey(t *testing.T) {
	t.Parallel()

	for name, store := range map[string]string{"stored": "file", "not stored": "none"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			fp0, fp2 := spec.Fingerprint(t, w.Keys[0]), spec.Fingerprint(t, w.Keys[2])
			keyFile := ""
			if store == "file" {
				keyFile = w.WriteKey(t, "stored.pem", w.Keys[2])
			}

			storeApp(t, w, spec.AppUser, store, keyFile, spec.KeyRecord{FP: fp2, Stored: store == "file", Holders: []string{spec.UserRepo}})
			w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
			newKey := w.WriteKey(t, "new.pem", w.Keys[2])

			res := w.App(t, "key", "rotate", "--fingerprint", fp0, "--import-key-file", newKey, "--forget-key", "--apply")
			wantExit(t, res, 0)

			if _, err := os.Stat(newKey); !os.IsNotExist(err) {
				t.Errorf("the new key's file: %v", err)
			}

			wantHolders(t, w, fp2, spec.UserRepo)

			if keys := w.Record(t)[0].Keys; len(keys) != 1 {
				t.Errorf("the old key is still recorded: %+v", keys)
			}

			if keyFile != "" {
				if _, err := os.Stat(keyFile); err != nil {
					t.Errorf("the stored key: %v", err)
				}
			}
		})
	}
}

// When only the new key's file can't be deleted, the rotation is done, and
// no command to finish it is named.
func TestAppKeyRotateThatCannotDeleteTheKeyFile(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	newKey := w.WriteKey(t, "new.pem", w.Keys[2])
	dir := filepath.Dir(newKey)

	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // A directory.
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // A directory.
			t.Error(err)
		}
	})

	// Only the key store holds the key, so no holder takes the new one.
	res := w.App(t, "key", "rotate", "--import-key-file", newKey, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "the rotation is done but for the new key's file")
	wantLacks(t, "stderr", res.Stderr, "Finish rotating the key with")

	app := w.Record(t)[0]
	if stored, err := os.ReadFile(app.KeyFile); err != nil || string(stored) != w.Keys[2].KeyPEM {
		t.Errorf("the key store doesn't hold the new key: %v", err)
	}
}

func TestAppKeyRotateStoppedNamesTheCommandToFinishIt(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t, spec.UserRepo)
	repoCreds(t, w, spec.UserRepo)
	failChange(w, http.MethodPut, "/repos/"+spec.UserRepo+"/actions/secrets/", 0)

	// A key got in the browser is left on disk even with nothing changed.
	res := runWithKey(t, w, spec.UserAppSlug, w.Keys[2], "key", "rotate", "--forget-key", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "Finish rotating the key with", "--import-key-file ", "--forget-key")

	wantNamedKeyFile(t, res.Stderr)
}

// A run after one that stopped part way through adding an organization's
// variables to the selection finishes adding them.
func TestAppKeyRotateRestoresTheOrganizationsVariables(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		spoil  func(w *spec.AppWorld)
		method string
	}{
		"a variable deleted":      {spoil: func(w *spec.AppWorld) { w.Fake.DeleteOrgVariable(spec.AppOrg, spec.VarSlug) }},
		"a variable not selected": {spoil: func(w *spec.AppWorld) { unselect(w) }},
		"a variable that can't be created": {
			spoil: func(w *spec.AppWorld) { w.Fake.DeleteOrgVariable(spec.AppOrg, spec.VarSlug) }, method: http.MethodPost,
		},
		"a variable that can't be selected": {spoil: func(w *spec.AppWorld) { unselect(w) }, method: http.MethodPut},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			more := orgHolding(t, w)
			w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[3].KeyPEM, Visibility: "selected", Repos: []int64{201}})

			for v, value := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[3]) {
				w.Fake.SetOrgVariable(spec.AppOrg, v, githubfake.OrgItem{Value: value, Visibility: "selected", Repos: []int64{201}})
			}

			tt.spoil(w)

			if tt.method != "" {
				failChange(w, tt.method, "/orgs/"+spec.AppOrg+"/actions/variables", 0)
			}

			res := w.App(t, append([]string{"key", "rotate", "--fingerprint", spec.Fingerprint(t, w.Keys[1]), "--no-browser", "--apply"}, more...)...)

			if tt.method != "" {
				wantExit(t, res, 1)
				wantContains(t, "stderr", res.Stderr, "adding a variable that names the app failed", "still lacks a variable naming the app")

				return
			}

			wantExit(t, res, 0)

			if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); !ok || !slices.Contains(v.Repos, 201) {
				t.Errorf("the slug variable = %+v, %v", v, ok)
			}
		})
	}
}

// unselect leaves the organization's slug variable selected for no
// repository.
func unselect(w *spec.AppWorld) {
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarSlug, githubfake.OrgItem{Value: spec.OrgAppSlug, Visibility: "selected"})
}

// With --forget-key, a key the record lacks and another key still held is a
// mistyped --key, not a rotation to finish.
func TestAppKeyRotateRefusesAMistypedKeyWithForgetKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	storeApp(t, w, spec.AppUser, "none", "")
	repoCreds(t, w, spec.UserRepo)
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	res := w.App(t, "key", "rotate", "--fingerprint", "SHA256:mistypedAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "--forget-key", "--apply",
		"--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]))
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "nothing holds the key SHA256:mistypedAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	wantNoAppChanges(t, w)
}

func TestAppKeyListLeavesOutAnotherAppsVariables(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fp := spec.Fingerprint(t, w.Keys[1])
	storeApp(t, w, spec.AppOrg, "none", "", spec.KeyRecord{FP: fp})

	for name, value := range map[string]string{spec.VarSlug: "another-app", spec.VarFingerprint: fp} {
		w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: value, Visibility: "all"})
		w.Fake.SetRepoVariable(spec.OrgRepo, name, value)
	}

	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})
	w.Fake.SetRepoSecret(spec.OrgRepo, spec.SecretKey, w.Keys[1].KeyPEM)

	res := w.App(t, "key", "list", "--verbose")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, spec.AppOrg+"'s variables name another app", spec.OrgRepo+"'s variables name another app")
	wantContains(t, "stdout", res.Stdout, fp)
	wantLacks(t, "stdout", res.Stdout, spec.OrgRepo)
	wantHolders(t, w, fp)
}

func TestAppKeyRotateNamesTheDownloadedKeyToFinishWith(t *testing.T) {
	t.Parallel()

	// The key is downloaded once GET /app is set to fail, or for a key that
	// isn't the app's.
	rotate := func(t *testing.T, key int, status int) (*spec.AppWorld, spec.Result) {
		t.Helper()

		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.UserAppFileStore(t, spec.UserRepo)
		repoCreds(t, w, spec.UserRepo)

		proc := w.StartApp(t, "key", "rotate", "--apply", "--no-browser")
		proc.WaitForStdout(t, waitingForKey)

		if status != 0 {
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/app", Times: 1, Status: status, Body: "broken read"})
		}

		downloadKey(t, w, spec.UserAppSlug, w.Keys[key])
		res := proc.Wait()
		wantExit(t, res, 1)

		return w, res
	}

	t.Run("the key can't be checked", func(t *testing.T) {
		t.Parallel()

		w, res := rotate(t, 2, http.StatusInternalServerError)
		wantContains(t, "stderr", res.Stderr, "can't check whether the key", "Finish rotating the key with",
			"also where another message here says to run this again")
		wantNamedKeyFile(t, res.Stderr)

		named := regexp.MustCompile(`checkmuxer github app (key rotate .*)`).FindStringSubmatch(res.Stderr)
		if named == nil {
			t.Fatalf("no command named:\n%s", res.Stderr)
		}

		wantExit(t, w.App(t, strings.Fields(named[1])...), 0)

		args := strings.Fields(named[1])
		keyFile := args[slices.Index(args, "--import-key-file")+1]

		if _, err := os.Stat(keyFile); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the new key's file is left: %v", err)
		}

		if sec, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); sec != w.Keys[2].KeyPEM {
			t.Error("the secret doesn't hold the new key")
		}

		wantHolders(t, w, spec.Fingerprint(t, w.Keys[2]), spec.UserRepo)
		wantNoDownload(t, w)
	})

	t.Run("the key is refused", func(t *testing.T) {
		t.Parallel()

		// GitHub has no Keys[3] for the app.
		_, res := rotate(t, 3, 0)
		wantContains(t, "stderr", res.Stderr, "isn't the app")
		wantLacks(t, "stderr", res.Stderr, "Finish rotating the key with")
	})
}
