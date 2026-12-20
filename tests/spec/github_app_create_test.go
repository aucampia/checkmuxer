package spec_test

import (
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestGitHubAppCreateRegistersTheAppAndStoresItsKey(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")

	if got := reg.Action.Scheme + "://" + reg.Action.Host + reg.Action.Path; got != spec.AppServer+"/settings/apps/new" {
		t.Errorf("form action = %s", reg.Action)
	}

	if len(reg.Action.Query().Get("state")) < 32 {
		t.Errorf("state = %q, want an unguessable one", reg.Action.Query().Get("state"))
	}

	m := reg.Manifest
	if !regexp.MustCompile(`^checkmuxer-[0-9a-f]{6}$`).MatchString(m.Name) {
		t.Errorf("name = %v", m.Name)
	}

	if m.Public || m.HookAttributes.Active {
		t.Errorf("the app is public or has a webhook: %+v", m)
	}

	if !strings.HasPrefix(m.RedirectURL, "http://127.0.0.1:") {
		t.Errorf("redirect_url = %v", m.RedirectURL)
	}

	if want := map[string]string{"checks": "write", "metadata": "read", "security_events": "write"}; !maps.Equal(m.DefaultPermissions, want) {
		t.Errorf("default_permissions = %v, want %v", m.DefaultPermissions, want)
	}

	res := reg.Finish(t)
	wantExit(t, res, 0)

	key := spec.Keys(t)[3]
	fp := spec.Fingerprint(t, key)
	keyFile := reg.World.UserKeyFile()

	info, err := os.Stat(keyFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %s: %v, %v", keyFile, info, err)
	}

	if got := readFile(t, keyFile); got != key.KeyPEM {
		t.Error("the key file isn't the app's key")
	}

	// B10: the key is named by its fingerprint, and the next command given.
	// The next commands, one a line, run the way checkmuxer was, on the
	// same host and data directory.
	tail := reg.World.Suggests()
	wantContains(t, "stdout", res.Stdout, fp,
		"\n  "+spec.Binary()+" github app install --repo="+spec.AppUser+"/NAME"+tail+"\n",
		"\n  "+spec.Binary()+" github app install --current-repo"+tail+"\n")
	wantLacks(t, "stdout", res.Stdout, "--org=", "--current-org")
	wantLacks(t, "stdout", res.Stdout+res.Stderr, "PRIVATE KEY")

	apps := reg.World.Record(t)
	if len(apps) != 1 || apps[0].Slug != "checkmuxer-new" || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile ||
		apps[0].Owner != spec.AppUser || apps[0].ID != 33 || apps[0].ClientID != "Iv23new" ||
		len(apps[0].Keys) != 1 || apps[0].Keys[0].Fingerprint != fp || !apps[0].Keys[0].Stored {
		t.Errorf("record = %+v", apps)
	}

	if info, err := os.Stat(reg.World.RecordPath()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("record %v, %v", info, err)
	}
}

func TestGitHubAppCreateSuggestsAPathAsAnAbsoluteOne(t *testing.T) {
	t.Parallel()

	// B14: checkmuxer run by a relative path suggests commands that start
	// with its absolute one, so they run from any directory.
	dir := filepath.Dir(spec.Binary())
	w := spec.NewRegistrationWorld(t, spec.AppUser, "User").In(dir).As("./checkmuxer")
	res := w.StartRegistration(t, "create", "--key-store", "file", "--no-browser", "--apply").Finish(t)
	wantExit(t, res, 0)

	abs, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}

	wantContains(t, "stdout", res.Stdout,
		"\n  "+filepath.Join(abs, "checkmuxer")+" github app install --current-repo"+w.Suggests()+"\n")
}

func TestGitHubAppCreateForAnOrganizationPutsTheKeyInItsSecret(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--apply")

	if reg.Action.Path != "/organizations/acme/settings/apps/new" || reg.Manifest.Name != "checkmuxer-acme" {
		t.Errorf("form action = %s, name = %v", reg.Action, reg.Manifest.Name)
	}

	res := reg.Finish(t)
	wantExit(t, res, 0)
	tail := reg.World.Suggests()
	wantContains(t, "stdout", res.Stdout,
		"\n  "+spec.Binary()+" github app install --repo="+spec.AppOrg+"/NAME"+tail+"\n",
		"\n  "+spec.Binary()+" github app install --current-repo"+tail+"\n",
		"\n  "+spec.Binary()+" github app install --org="+spec.AppOrg+tail+"\n",
		"\n  "+spec.Binary()+" github app install --current-org"+tail+"\n")

	key := spec.Keys(t)[3]
	fp := spec.Fingerprint(t, key)

	// B8: store org is the organization's secret and variables, visible to
	// no repository yet.
	sec, ok := reg.World.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
	if !ok || sec.Value != key.KeyPEM || sec.Visibility != "selected" || len(sec.Repos) != 0 {
		t.Errorf("secret = %+v, %v", sec, ok)
	}

	for name, want := range map[string]string{
		"CHECKMUXER_APP_ID": "33", "CHECKMUXER_APP_CLIENT_ID": "Iv23new", "CHECKMUXER_APP_SLUG": "checkmuxer-new", "CHECKMUXER_APP_KEY_FINGERPRINT": fp,
	} {
		if v, ok := reg.World.Fake.OrgVariable(spec.AppOrg, name); !ok || v.Value != want || v.Visibility != "selected" || len(v.Repos) != 0 {
			t.Errorf("%s = %+v, %v", name, v, ok)
		}
	}

	// B2: the key goes on stdin, shown by fingerprint.
	wantContains(t, "stdout", res.Stdout,
		"$ GH_HOST=github.example gh secret set CHECKMUXER_APP_PRIVATE_KEY --org acme --visibility selected --no-repos-selected (private key "+fp+" on stdin)")
	wantLacks(t, "stdout", res.Stdout, "PRIVATE KEY-----")

	runs := reg.World.GHRuns(t)
	for _, r := range runs {
		if strings.Contains(strings.Join(r.Args, " "), "PRIVATE KEY") {
			t.Errorf("the key is in gh's arguments: %v", r.Args)
		}
	}

	if _, err := os.Stat(filepath.Join(reg.World.DataDir(), "keys")); err == nil {
		t.Error("store org wrote the key to disk")
	}

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].KeyStore != "org" || len(apps[0].Keys) != 1 || apps[0].Keys[0].Holders[0] != spec.AppOrg {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppCreateRefusesAReturnFromAnotherRegistration(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")

	if status := reg.ReturnFromGitHub(t, "not-the-state"); status != http.StatusBadRequest {
		t.Errorf("a wrong state = %d, want 400", status)
	}

	for _, r := range reg.World.Fake.Requests() {
		if strings.HasPrefix(r.Path, "/app-manifests/") {
			t.Errorf("converted a code with the wrong state: %+v", r)
		}
	}

	wantExit(t, reg.Finish(t), 0)
}

func TestGitHubAppCreateWithoutApplyRegistersNothing(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "create", "--owner", spec.AppOrg)
	wantExit(t, res, 0)

	// B1: the manifest, the owner, the store and what it would set.
	wantContains(t, "stdout", res.Stdout, `"name": "checkmuxer-acme"`, "the organization acme", "key store org",
		"would run: GH_HOST=github.example gh secret set CHECKMUXER_APP_PRIVATE_KEY --org acme --visibility selected --no-repos-selected (the new private key on stdin)",
		"Nothing was registered")
	wantLacks(t, "stderr", res.Stderr, "registration page")
	wantNoChanges(t, w)

	if w.Record(t) != nil {
		t.Error("wrote the App record")
	}
}

func TestGitHubAppCreateStopsBeforeRegistering(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name     string
		record   bool
		orgCreds bool
		args     []string
		env      []string
		want     string
	}{
		{"a second app", true, false, []string{"create", "--key-store", "file"}, nil, "checkmuxer github app delete --owner octo-user --hostname " + spec.AppHost},
		// The host goes in the command it names, wherever it came from.
		{"a second app on a host given with --hostname", true, false, []string{"create", "--key-store", "file", "--hostname", spec.AppHost},
			[]string{"GH_HOST", ""}, "checkmuxer github app delete --owner octo-user --hostname " + spec.AppHost},
		{"a second app on gh's default host", true, false, []string{"create", "--key-store", "file"},
			[]string{"GH_HOST", ""}, "checkmuxer github app delete --owner octo-user --hostname " + spec.AppHost},
		{"store org for a personal account", false, false, []string{"create", "--key-store", "org"}, nil, "--key-store org is for an organization"},
		{"store org without admin:org", false, false, []string{"create", "--owner", spec.AppOrg, "--key-store", "org"},
			[]string{"CHECKMUXER_SPEC_GH_SCOPES", "repo"}, "gh auth refresh --hostname " + spec.AppHost + " -s admin:org"},
		// The organization's credentials, with no record of them here,
		// aren't written over.
		{"store org where the organization holds an app's credentials", false, true, []string{"create", "--owner", spec.AppOrg, "--key-store", "org"},
			nil, "acme holds the app checkmuxer-acme's credentials already"},
		// B24: keyring, the default on GitHub Free, which the test has none of.
		{"no working keyring", false, false, []string{"create", "--owner", spec.FreeOrg}, nil, "the system keyring doesn't work"},
		{"--owner a personal account", false, false, []string{"create", "--owner", spec.AppUser}, nil, "is a personal account"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			if tt.record {
				w.UserAppFileStore(t)
			}

			if tt.orgCreds {
				w.SetOrgCreds(t)
			}

			w.Env = w.Env.With(tt.env...)
			res := w.App(t, append(tt.args, "--apply", "--no-browser")...)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want)
			wantLacks(t, "stderr", res.Stderr, "registration page")
		})
	}
}

func TestGitHubAppCreateWarnsOfOrganizationCredentialsOnGitHubFree(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	res := w.App(t, "create", "--owner", spec.FreeOrg, "--key-store", "org")

	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "freeco is on GitHub Free", "public repositories only")
}

func TestGitHubAppCreateNeverWritesOverAKeyFile(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile := filepath.Join(t.TempDir(), "key.pem")

	if err := os.WriteFile(keyFile, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := w.App(t, "create", "--key-file", keyFile, "--apply", "--no-browser")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, keyFile+" is there already")
	wantLacks(t, "stderr", res.Stderr, "registration page")

	if got := readFile(t, keyFile); got != "keep me" {
		t.Errorf("key file = %q, overwritten", got)
	}
}

// B13: what lands in the key store while the browser flow runs is never
// written over: the key goes to a file of its own instead, and the app is
// recorded with store file.
func TestGitHubAppCreateNeverWritesOverWhatTheStoreGetsDuringTheBrowserFlow(t *testing.T) {
	t.Parallel()

	t.Run("org", func(t *testing.T) {
		t.Parallel()

		reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply")
		reg.World.SetOrgCreds(t)

		res := reg.Finish(t)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "acme holds the app checkmuxer-acme's credentials already")

		if sec, _ := reg.World.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Value != reg.World.Keys[1].KeyPEM {
			t.Error("wrote over the organization's secret")
		}

		if v, _ := reg.World.Fake.OrgVariable(spec.AppOrg, spec.VarSlug); v.Value != spec.OrgAppSlug {
			t.Errorf("%s = %q, written over", spec.VarSlug, v.Value)
		}

		keyFile := filepath.Join(reg.World.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")
		wantFallback(t, reg.World, res, keyFile)
	})

	t.Run("file", func(t *testing.T) {
		t.Parallel()

		reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")
		keyFile := reg.World.UserKeyFile()

		if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(keyFile, []byte(reg.World.Keys[2].KeyPEM), 0o600); err != nil {
			t.Fatal(err)
		}

		res := reg.Finish(t)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, keyFile+" is there already")

		if got := readFile(t, keyFile); got != reg.World.Keys[2].KeyPEM {
			t.Error("wrote over the key file")
		}

		wantFallback(t, reg.World, res, keyFile+".1")
	})
}

// wantFallback checks that the new app's key went to path, named in the
// output, and the app is recorded with store file there.
func wantFallback(t *testing.T, w *spec.AppWorld, res spec.Result, path string) {
	t.Helper()

	key := spec.Keys(t)[3]

	if got := readFile(t, path); got != key.KeyPEM {
		t.Errorf("%s isn't the new app's key", path)
	}

	wantContains(t, "stderr", res.Stderr, path)

	if apps := w.Record(t); len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != path {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppSetupKeepsTheKeyInMemory(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "setup", "--repo", spec.UserRepo, "--apply")
	reg.Register(t)
	reg.Proc.WaitForStdout(t, installMsg)
	reg.World.Fake.Install(33, spec.AppUser, "selected", spec.UserRepo)

	res := reg.Proc.Wait()
	wantExit(t, res, 0)

	key := spec.Keys(t)[3]
	fp := spec.Fingerprint(t, key)

	// B11: with store none, the key ends up in the repository's secret alone.
	wantRepoCreds(t, reg.World, spec.UserRepo, 33, "checkmuxer-new", "Iv23new", key)

	if err := filepath.WalkDir(filepath.Dir(reg.World.DataDir()), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && strings.HasSuffix(path, ".pem") {
			t.Errorf("the key touched the disk: %s", path)
		}

		return nil
	}); err != nil {
		t.Fatal(err)
	}

	wantContains(t, "stdout", res.Stdout, "(private key "+fp+" on stdin)")

	apps := reg.World.Record(t)
	if len(apps) != 1 || apps[0].KeyStore != "none" || len(apps[0].Keys) != 1 || apps[0].Keys[0].Fingerprint != fp ||
		len(apps[0].Keys[0].Holders) != 1 || apps[0].Keys[0].Holders[0] != spec.UserRepo {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppSetupWritesTheKeyWhenTheInstallFails(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "setup", "--repo", spec.UserRepo, "--apply")
	reg.Register(t)
	reg.Proc.WaitForStdout(t, installMsg)

	if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := reg.Proc.Wait()
	wantExit(t, res, 1)

	keyFile := reg.World.UserKeyFile()
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	wantContains(t, "stderr", res.Stderr, "checkmuxer github app install --repo "+spec.UserRepo+" --key-file "+keyFile+" --apply")
	wantNoRepoCreds(t, reg.World, spec.UserRepo)
}

func TestGitHubAppSetupChecksTheRepositoryBeforeRegistering(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.SetRepoCreds(t, spec.UserRepo, 9, "other", "Iv23other", w.Keys[2])

	res := w.App(t, "setup", "--repo", spec.UserRepo, "--apply", "--no-browser")

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.Fingerprint(t, w.Keys[2]), "install --force")
	wantLacks(t, "stderr", res.Stderr, "registration page")
}

var waitingForRecord = regexp.MustCompile(`another checkmuxer command has the App record open; waiting for it`)

// B6: create --apply holds the App record's lock through the browser flow, so
// a second command that writes the record waits, saying so, and Ctrl-C stops
// the wait. One that waits it out finds the app recorded.
func TestGitHubAppCreateHoldsTheRecordThroughTheBrowserFlow(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")

	stopped := reg.World.StartApp(t, "create", "--key-store", "file", "--no-browser", "--apply")
	stopped.WaitForStderr(t, waitingForRecord)

	waiting := reg.World.StartApp(t, "create", "--key-store", "file", "--no-browser", "--apply")
	waiting.WaitForStderr(t, waitingForRecord)

	if err := stopped.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := stopped.Wait()
	wantExit(t, res, 1)
	wantLacks(t, "stderr", res.Stderr, "http://127.0.0.1:")

	wantExit(t, reg.Finish(t), 0)

	res = waiting.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.AppUser+" already has the app checkmuxer-new")
	wantLacks(t, "stderr", res.Stderr, "http://127.0.0.1:")

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].ID != spec.NewAppID {
		t.Errorf("record = %+v", apps)
	}
}
