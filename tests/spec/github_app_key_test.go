package spec_test

import (
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestGitHubAppKeyListReadsHoldersFromGitHub(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fp0, fp2, fp3 := spec.Fingerprint(t, w.Keys[0]), spec.Fingerprint(t, w.Keys[2]), spec.Fingerprint(t, w.Keys[3])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: fp0, Holders: []string{spec.UserRepo}},
		spec.KeyRecord{FP: fp3, Orphaned: true}))

	// B21: UserRepo holds another key than the record says, set from another
	// computer.
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	res := w.App(t, "key", "list")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, fp2+", held by octo-user/tools", fp0+", held by nothing, orphaned",
		spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/key_pairs")
	wantContains(t, "stderr", res.Stderr, "the key "+fp2+" is held by octo-user/tools but isn't in the App record",
		"says octo-user/tools holds the key "+fp0, "the key "+fp3+" is orphaned", "key forget --owner octo-user --fingerprint "+fp3)
	wantNoChanges(t, w)

	apps := w.Record(t)
	got := map[string][]string{}

	for _, k := range apps[0].Keys {
		got[k.Fingerprint] = k.Holders
	}

	if !slices.Equal(got[fp2], []string{spec.UserRepo}) || len(got[fp0]) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppKeyForgetDropsAnOrphanedKeyOnly(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fp2, fp3 := spec.Fingerprint(t, w.Keys[2]), spec.Fingerprint(t, w.Keys[3])
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "",
		spec.KeyRecord{FP: fp2, Holders: []string{spec.UserRepo}},
		spec.KeyRecord{FP: fp3, Orphaned: true}))
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])

	res := w.App(t, "key", "forget", "--fingerprint", fp2, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "still held by octo-user/tools")

	res = w.App(t, "key", "forget", "--fingerprint", "SHA256:unknownAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "has no key SHA256:unknownAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")

	res = w.App(t, "key", "forget", "--fingerprint", fp3)
	wantExit(t, res, 0)

	if apps := w.Record(t); len(apps[0].Keys) != 2 {
		t.Error("forgot without --apply")
	}

	res = w.App(t, "key", "forget", "--fingerprint", fp3, "--apply")
	wantExit(t, res, 0)

	if apps := w.Record(t); len(apps[0].Keys) != 1 || apps[0].Keys[0].Fingerprint != fp2 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppKeyRotateGivesTheNewKeyToEveryHolder(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := w.UserAppFileStore(t, spec.UserRepo, spec.UserSite)
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
	w.SetRepoCreds(t, spec.UserSite, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

	newKey := w.WriteKey(t, "new.pem", w.Keys[2])
	fp0, fp2 := spec.Fingerprint(t, w.Keys[0]), spec.Fingerprint(t, w.Keys[2])

	res := w.App(t, "key", "rotate", "--import-key-file", newKey, "--apply")
	wantExit(t, res, 0)

	// B17: every holder and the store get the new key.
	for _, repo := range []string{spec.UserRepo, spec.UserSite} {
		wantRepoCreds(t, w, repo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
	}

	if got := readFile(t, keyFile); got != w.Keys[2].KeyPEM {
		t.Error("the stored key isn't the new one")
	}

	if info, err := os.Stat(keyFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the stored key's mode = %v", info)
	}

	if _, err := os.Stat(newKey); !os.IsNotExist(err) {
		t.Error("the new key's file is still there")
	}

	// B13: replacing the stored key names the key it replaces.
	wantContains(t, "stdout", res.Stdout, "replacing the stored key "+fp0+" in "+keyFile)

	// B18: the old key is orphaned, and its page opened.
	wantContains(t, "stderr", res.Stderr, "the key "+fp0+" is now held by nothing")

	if opened := w.Opened(t); len(opened) != 1 || !strings.HasSuffix(opened[0], "/key_pairs") {
		t.Errorf("opened %v", opened)
	}

	got := map[string]bool{}

	for _, k := range w.Record(t)[0].Keys {
		got[k.Fingerprint] = k.Orphaned
		if k.Fingerprint == fp2 && (!k.Stored || len(k.Holders) != 2) {
			t.Errorf("new key = %+v", k)
		}
	}

	if orphaned, ok := got[fp0]; !ok || !orphaned {
		t.Errorf("old key orphaned = %v, %v", orphaned, ok)
	}
}

func TestGitHubAppKeyRotateRefusesTheSameKeyAndAnotherAppsKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	res := w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "same.pem", w.Keys[0]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "is the old one")

	res = w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "other.pem", w.Keys[1]), "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "isn't the app checkmuxer-octo's")
	wantNoChanges(t, w)
}

// B13: a key store holding anything but the key the App record says is
// there isn't written over, and nothing changes.
func TestGitHubAppKeyRotateNeverWritesOverWhatTheStoreHolds(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		there func(w *spec.AppWorld) string
		want  func(t *testing.T, w *spec.AppWorld) string
	}{
		{"another key", func(w *spec.AppWorld) string { return w.Keys[3].KeyPEM }, func(t *testing.T, w *spec.AppWorld) string {
			t.Helper()

			return "holds the key " + spec.Fingerprint(t, w.Keys[3]) + " already"
		}},
		{"what isn't a key", func(*spec.AppWorld) string { return "not a key\n" }, func(*testing.T, *spec.AppWorld) string {
			return "holds something that isn't a key"
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			keyFile := w.UserAppFileStore(t, spec.UserRepo)
			w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])

			if err := os.WriteFile(keyFile, []byte(tt.there(w)), 0o600); err != nil {
				t.Fatal(err)
			}

			res := w.App(t, "key", "rotate", "--import-key-file", w.WriteKey(t, "new.pem", w.Keys[2]), "--apply")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, keyFile+" "+tt.want(t, w), spec.Fingerprint(t, w.Keys[0]), "move it elsewhere")
			wantNoChanges(t, w)

			if got := readFile(t, keyFile); got != tt.there(w) {
				t.Error("wrote over the key store")
			}
		})
	}
}

func TestGitHubAppCommandsNeedOwnerWithSeveralApps(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	two := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", "") +
		strings.TrimPrefix(spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", ""), "apps:\n")
	w.WriteRecord(t, two)

	for _, args := range [][]string{{"delete"}, {"key", "list"}, {"key", "rotate"}, {"key", "forget", "--fingerprint", "SHA256:xAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}} {
		res := w.App(t, args...)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "pick one with --owner: octo-user, acme")
	}
}

func TestGitHubAppOpensTheBrowserWithBROWSER(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	// B19: BROWSER is split into words, with the URL last.
	w.Env["BROWSER"] += " --new-window 'a b'"
	w.Fake.DeleteApp(spec.UserAppID)
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	res := w.App(t, "delete", "--apply")
	wantExit(t, res, 0)

	if opened := w.Opened(t); len(opened) != 1 || opened[0] != "--new-window a b "+spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/advanced" {
		t.Errorf("opened %q", opened)
	}

	// --no-browser prints the URL alone.
	w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "none", ""))

	res = w.App(t, "delete", "--no-browser", "--apply")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, spec.AppServer+"/settings/apps/"+spec.UserAppSlug+"/advanced")

	if len(w.Opened(t)) != 1 {
		t.Errorf("opened the browser with --no-browser: %v", w.Opened(t))
	}
}

func TestGitHubAppStopsOnARateLimit(t *testing.T) {
	t.Parallel()

	t.Run("gh", func(t *testing.T) {
		t.Parallel()

		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.UserAppFileStore(t)
		w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
		w.Fake.Fail(githubfake.Failure{Method: http.MethodPost, PathPrefix: "/repos/octo-user/tools/actions/variables", Times: 1,
			Status: http.StatusForbidden, Body: "API rate limit exceeded for user ID 1."})

		// B23: stopped at once, without retrying, with what was done and what
		// wasn't.
		res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "hit GitHub's rate limit; stopped without retrying", "Not done:", "give octo-user/tools the app's credentials")

		if changes := w.Changes(); len(changes) != 1 {
			t.Errorf("changed on after the rate limit: %v", changes)
		}
	})

	t.Run("signed as the app", func(t *testing.T) {
		t.Parallel()

		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.UserAppFileStore(t)
		w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, PathPrefix: "/repos/octo-user/tools/installation", Times: 1,
			Status: http.StatusForbidden, ResetIn: time.Hour})

		res := w.App(t, "install", "--repo", spec.UserRepo, "--apply")
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "GET /repos/octo-user/tools/installation hit GitHub's rate limit", "run it again after")
		wantNoChanges(t, w)
	})
}

func TestGitHubAppExitStatus(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	// B22: 2 for wrong flags, 1 for a refusal, 0 for a dry run.
	for _, tt := range []struct {
		args []string
		code int
	}{
		{[]string{"install", "--repo", spec.UserRepo, "--org", spec.AppOrg}, 2},
		{[]string{"install"}, 2},
		{[]string{"install", "--repo", "not-a-repo"}, 2},
		{[]string{"setup", "--repo", "not-a-repo"}, 2},
		{[]string{"setup", "--key-store", "file", "--key-file", "/k.pem"}, 2},
		{[]string{"create", "--key-store", "file", "--key-file", "/k.pem"}, 2},
		{[]string{"install", "--repo", spec.UserRepo, "--key-source", "new", "--import-key-file", "/k.pem"}, 2},
		{[]string{"uninstall"}, 2},
		{[]string{"install", "--repo", spec.UserRepo, "--key-source", "repo"}, 1},
		{[]string{"install", "--repo", spec.UserRepo}, 0},
	} {
		res := w.App(t, tt.args...)
		if res.ExitCode != tt.code {
			t.Errorf("%v: exit code = %d, want %d\n%s", tt.args, res.ExitCode, tt.code, res.Stderr)
		}
	}
}

func TestGitHubAppHostname(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	// I14: GITHUB_SERVER_URL naming another host stops it.
	other := *w
	other.Env = w.Env.With("GITHUB_SERVER_URL", "https://github.com")
	res := other.App(t, "install", "--repo", spec.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "GITHUB_SERVER_URL is https://github.com, another host than github.example")

	// gh not logged in to the host.
	res = w.App(t, "install", "--repo", spec.UserRepo, "--hostname", "ghe.example")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "gh auth login --hostname ghe.example")
}

func TestGitHubAppCurrentRepo(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	delete(w.Env, "GH_HOST")

	dir := t.TempDir()
	git := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	git("init", "-q")
	git("remote", "add", "origin", "https://"+spec.AppHost+"/"+spec.UserRepo+".git")

	w.Env["CHECKMUXER_SPEC_GH_REPO"] = spec.UserRepo
	opts := w.Options()
	opts.Dir = dir

	// I7: the repository and its host from the working directory, printed.
	res := spec.Checkmuxer(t, opts, "github", "app", "install", "--current-repo")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Using the working directory's repository, octo-user/tools.", "would open")

	// --current-org refuses a personal account's repository.
	res = spec.Checkmuxer(t, opts, "github", "app", "install", "--current-org")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "octo-user, the owner of octo-user/tools, is a personal account")

	// R8: several remotes on the host and no default stop it.
	git("remote", "add", "upstream", "git@"+spec.AppHost+":"+spec.AppUser+"/upstream.git")

	res = spec.Checkmuxer(t, opts, "github", "app", "install", "--current-repo")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "origin, upstream", "gh repo set-default", "--repo OWNER/NAME")

	// A default that can't be read isn't taken for none.
	failing := opts
	failing.Env = opts.Env.With("CHECKMUXER_SPEC_GH_DEFAULT_REPO_ERROR", "could not read the git config")

	res = spec.Checkmuxer(t, failing, "github", "app", "install", "--current-repo")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "default repository", "could not read the git config")

	opts.Env = opts.Env.With("CHECKMUXER_SPEC_GH_DEFAULT_REPO", spec.UserRepo)

	res = spec.Checkmuxer(t, opts, "github", "app", "install", "--current-repo")
	wantExit(t, res, 0)
}
