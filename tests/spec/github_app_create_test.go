package spec_test

import (
	"errors"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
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

	// B2: the key goes to GitHub encrypted, shown by fingerprint.
	wantContains(t, "stdout", res.Stdout,
		"$ GH_HOST=github.example gh api --method PUT orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY -f visibility=selected "+
			"-F 'selected_repository_ids[]' -f encrypted_value=<private key "+fp+", encrypted> -f key_id=<public-key-id>")
	wantLacks(t, "stdout", res.Stdout, "PRIVATE KEY-----")

	for _, r := range reg.World.GHRuns(t) {
		if strings.Contains(strings.Join(r.Args, " "), "PRIVATE KEY") {
			t.Errorf("the key is in gh's arguments: %v", r.Args)
		}
	}

	for _, r := range reg.World.Fake.Requests() {
		if strings.Contains(r.Path, "/actions/") && strings.Contains(string(r.Body), "PRIVATE KEY") {
			t.Errorf("the key went to GitHub unencrypted: %s %s", r.Method, r.Path)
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
		"would run: GH_HOST=github.example gh api --method PUT orgs/acme/actions/secrets/CHECKMUXER_APP_PRIVATE_KEY -f visibility=selected "+
			"-F 'selected_repository_ids[]' -f encrypted_value=<the new private key, encrypted> -f key_id=<public-key-id>",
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
		{"a second app", true, false, []string{"create", "--key-store", "file"}, nil, "github app delete --owner octo-user --hostname " + spec.AppHost},
		// The host goes in the command it names, wherever it came from.
		{"a second app on a host given with --hostname", true, false, []string{"create", "--key-store", "file", "--hostname", spec.AppHost},
			[]string{"GH_HOST", ""}, "github app delete --owner octo-user --hostname " + spec.AppHost},
		{"a second app on gh's default host", true, false, []string{"create", "--key-store", "file"},
			[]string{"GH_HOST", ""}, "github app delete --owner octo-user --hostname " + spec.AppHost},
		{"store org for a personal account", false, false, []string{"create", "--key-store", "org"}, nil, "--key-store org is for an organization"},
		{"store org without admin:org", false, false, []string{"create", "--owner", spec.AppOrg, "--key-store", "org"},
			[]string{"CHECKMUXER_SPEC_GH_SCOPES", "repo"}, "gh auth refresh --hostname " + spec.AppHost + " -s admin:org"},
		// The organization's credentials, with no record of them here,
		// aren't written over.
		{"store org where the organization holds an app's credentials", false, true, []string{"create", "--owner", spec.AppOrg, "--key-store", "org"},
			nil, "acme holds the app checkmuxer-acme's credentials already"},
		// B24: keyring, the default on GitHub Free, which the test has none of.
		{noKeyring, false, false, []string{"create", "--owner", spec.FreeOrg}, nil, "the system keyring doesn't work"},
		{"--owner another personal account", false, false, []string{"create", "--owner", spec.OtherUser}, nil, "is a personal account"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.name == noKeyring {
				skipWithoutDBusKeyring(t)
			}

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

	wantContains(t, "stdout", res.Stdout, "-f encrypted_value=<private key "+fp+", encrypted>")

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

	wantContains(t, "stderr", res.Stderr, "checkmuxer github app install --repo "+spec.UserRepo+" --import-key-file "+keyFile+" --apply")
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

// B5: when the key file --key-file names can't be written, the key goes to
// the default path, and the command the output names puts it at the path
// asked for once it can be written.
func TestGitHubAppCreateRunAgainPutsTheKeyInTheKeyFileAsked(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}

	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	keyFile := filepath.Join(dir, "app.pem")

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-file", keyFile, "--apply")
	res := reg.Finish(t)
	wantExit(t, res, 1)

	m := regexp.MustCompile(`github app (create [^\n]*--apply)`).FindStringSubmatch(res.Stderr)
	if m == nil {
		t.Fatalf("stderr names no create command:\n%s", res.Stderr)
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	again := reg.World.App(t, strings.Fields(m[1])...)
	wantExit(t, again, 0)

	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("%s doesn't hold the app's key", keyFile)
	}

	if apps := reg.World.Record(t); len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile {
		t.Errorf("record = %+v", apps)
	}

	if _, err := os.Stat(reg.World.UserKeyFile()); !os.IsNotExist(err) {
		t.Errorf("the key written to %s so it wasn't lost is still there: %v", reg.World.UserKeyFile(), err)
	}
}

// B5: a create stopped after it wrote the key file, which then wrote the
// key beside it so it wasn't lost, takes the key file it wrote when run
// again, keeping the app's other keys; a key file holding another key is
// still never written over.
func TestGitHubAppCreateRunAgainTakesTheKeyFileItWrote(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		key  int
		// fifo makes the key file a FIFO with no writer, which a read
		// would wait on for ever.
		fifo bool
		// readable makes the key file readable by others.
		readable bool
		exit     int
		refusal  string
	}{
		{"the app's key", 0, false, false, 0, ""},
		{"another key", 1, false, false, 1, "is never written over"},
		{"a FIFO", 0, true, false, 1, "is never written over"},
		{"the app's key, readable by others", 0, false, true, 1, "others can read it"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			keyFile := w.UserKeyFile()
			fallback := keyFile + ".1"

			if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(fallback, []byte(w.Keys[0].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			if tt.fifo {
				if err := syscall.Mkfifo(keyFile, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(keyFile, []byte(w.Keys[tt.key].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			if tt.readable {
				if err := os.Chmod(keyFile, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			record := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true},
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2]), Orphaned: true})
			w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: file\n    keys:\n", 1))

			res := w.App(t, "create", "--key-store", "file", "--apply")
			wantExit(t, res, tt.exit)

			if tt.exit != 0 {
				wantContains(t, "stderr", res.Stderr, tt.refusal)

				if _, err := os.Stat(fallback); err != nil {
					t.Errorf("the fallback key file is gone: %v", err)
				}

				return
			}

			apps := w.Record(t)
			if len(apps) != 1 || apps[0].KeyFile != keyFile || len(apps[0].Keys) != 2 ||
				!apps[0].Keys[0].Stored || apps[0].Keys[1].Fingerprint != spec.Fingerprint(t, w.Keys[2]) || !apps[0].Keys[1].Orphaned {
				t.Errorf("record = %+v", apps)
			}

			wantLacks(t, "record", readFile(t, w.RecordPath()), "unfinished")

			if _, err := os.Stat(fallback); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", fallback, err)
			}
		})
	}
}

// B13: create run again for an app it left unfinished writes over the
// organization's secret only when the App record says that create set it;
// one that something else set meanwhile is left alone.
func TestGitHubAppCreateRunAgainLeavesAnotherAppsSecret(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fallback := filepath.Join(w.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")

	if err := os.MkdirAll(filepath.Dir(fallback), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fallback, []byte(w.Keys[1].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	record := spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", fallback,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true})
	w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: org\n    keys:\n", 1))

	other := githubfake.OrgItem{Value: w.Keys[3].KeyPEM, Visibility: "selected"}
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, other)

	res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "which --key-store org would write over")

	if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Value != other.Value {
		t.Errorf("%s's secret was written over", spec.AppOrg)
	}
}

// B5: create run again for an app it left unfinished, whose complete
// credentials install --org gave the organization meanwhile, whichever store
// it was unfinished in, leaves them visible to the repositories they are;
// partial credentials are the unfinished app's only for the store it was
// putting the key in.
func TestGitHubAppCreateRunAgainKeepsWhatTheOrganizationsCredentialsReach(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name       string
		unfinished string
		// partial leaves the organization's secret out.
		partial bool
		exit    int
	}{
		{"complete, unfinished in org", "org", false, 0},
		{"complete, unfinished in file", "file", false, 0},
		{"complete, unfinished in keyring", "keyring", false, 0},
		{"partial, unfinished in org", "org", true, 0},
		{"partial, unfinished in file", "file", true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			fallback := filepath.Join(w.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")

			if err := os.MkdirAll(filepath.Dir(fallback), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(fallback, []byte(w.Keys[1].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			holders := []string{spec.AppOrg}
			if tt.partial {
				holders = nil
			}

			record := spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true, Holders: holders})
			w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: "+tt.unfinished+"\n    keys:\n", 1))

			if !tt.partial {
				w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "all"})
			}

			for name, v := range spec.AppVarValues(t, spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, w.Keys[1]) {
				w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "all"})
			}

			if tt.partial {
				w.Fake.DeleteOrgVariable(spec.AppOrg, spec.VarFingerprint)
			}

			res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply")
			wantExit(t, res, tt.exit)

			if tt.exit != 0 {
				wantContains(t, "stderr", res.Stderr, "which --key-store org would write over")

				return
			}

			if !tt.partial {
				if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Visibility != "all" {
					t.Errorf("%s's secret is visible to %s, not all", spec.AppOrg, sec.Visibility)
				}

				for _, name := range spec.AppVars() {
					if v, _ := w.Fake.OrgVariable(spec.AppOrg, name); v.Visibility != "all" {
						t.Errorf("%s's %s is visible to %s, not all", spec.AppOrg, name, v.Visibility)
					}
				}
			}

			if apps := w.Record(t); len(apps) != 1 || apps[0].KeyStore != "org" || apps[0].KeyFile != "" {
				t.Errorf("record = %+v", apps)
			}

			if _, err := os.Stat(fallback); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", fallback, err)
			}
		})
	}
}

// B5: create run again that sets the organization's secret and then fails
// lists what it did, and records that the secret is the app's and that org is
// the store being finished, whichever store the app was unfinished in, so
// running it once more finishes rather than refusing the secret as another
// app's.
func TestGitHubAppCreateRunAgainTwiceFinishes(t *testing.T) {
	t.Parallel()

	for _, unfinished := range []string{"org", "file", "keyring"} {
		t.Run("unfinished in "+unfinished, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			fallback := filepath.Join(w.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")

			if err := os.MkdirAll(filepath.Dir(fallback), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(fallback, []byte(w.Keys[1].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			record := spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true})
			w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: "+unfinished+"\n    keys:\n", 1))

			w.Fake.Fail(githubfake.Failure{Method: http.MethodPost, Path: "/orgs/acme/actions/variables", Times: 1, Status: http.StatusInternalServerError})

			args := []string{"create", "--owner", spec.AppOrg, "--key-store", "org", "--apply"}
			first := w.App(t, args...)
			wantExit(t, first, 1)

			// B4: it lists what it did and what it didn't.
			wantContains(t, "stderr", first.Stderr, "Stopped part way.\n",
				"Partly done:\n  - store its key in key store org\n",
				"Not done:\n  - record the app with key store org\n  - delete the key file "+fallback+"\n")

			res := w.App(t, args...)
			wantExit(t, res, 0)

			if sec, _ := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); sec.Value != w.Keys[1].KeyPEM {
				t.Errorf("%s's secret doesn't hold the app's key", spec.AppOrg)
			}

			if apps := w.Record(t); len(apps) != 1 || apps[0].KeyStore != "org" {
				t.Errorf("record = %+v", apps)
			}
		})
	}
}

// B4: create run again for an unfinished app stops before it changes
// anything when the App record can't be written, rather than set the
// organization's secret and lose the record of it.
func TestGitHubAppCreateRunAgainStopsWhenTheRecordCantBeWritten(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{
		{"create", "--owner", spec.AppOrg, "--key-store", "org"},
		{"setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--key-store", "org"},
	} {
		t.Run(args[0], func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root writes in a read-only directory")
			}

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			fallback := filepath.Join(w.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")

			if err := os.MkdirAll(filepath.Dir(fallback), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(fallback, []byte(w.Keys[1].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			record := spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true})
			w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: org\n    keys:\n", 1))

			// The lock file is there, so the record's write fails rather than
			// taking its lock.
			if err := os.WriteFile(w.RecordPath()+".lock", nil, 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Chmod(w.DataDir(), 0o500); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() {
				if err := os.Chmod(w.DataDir(), 0o700); err != nil {
					t.Error(err)
				}
			})

			res := w.App(t, append(args, "--no-browser", "--apply")...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "can't write the App record")

			if _, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); ok {
				t.Errorf("%s's secret was set", spec.AppOrg)
			}
		})
	}
}

// B4: create run again for an unfinished app whose recorded key file is a
// FIFO stops, rather than wait on it for ever holding the App record's lock.
func TestGitHubAppCreateRunAgainRefusesAFallbackThatIsAFIFO(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	fallback := filepath.Join(w.DataDir(), "keys", spec.AppHost, spec.AppOrg+".private-key.pem")

	if err := os.MkdirAll(filepath.Dir(fallback), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := syscall.Mkfifo(fallback, 0o600); err != nil {
		t.Fatal(err)
	}

	record := spec.AppRecord(spec.AppOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "file", fallback,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[1]), Stored: true})
	w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: org\n    keys:\n", 1))

	res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "is not a regular file")
}

// create and setup stop before registering when the App record can't be
// written, so no app is registered that nothing records.
func TestGitHubAppCreateAndSetupStopWhenTheRecordCantBeWritten(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root writes in a read-only directory")
	}

	for _, args := range [][]string{
		{"create", "--key-store", "file"},
		{"setup", "--repo", spec.UserRepo, "--key-store", "none"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()

			// The lock file is there, so the record's write fails rather
			// than taking its lock.
			w := spec.NewAppWorld(t, spec.WorldOptions{})
			if err := os.MkdirAll(w.DataDir(), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(w.RecordPath()+".lock", nil, 0o600); err != nil {
				t.Fatal(err)
			}

			if err := os.Chmod(w.DataDir(), 0o500); err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() {
				if err := os.Chmod(w.DataDir(), 0o700); err != nil {
					t.Error(err)
				}
			})

			res := w.App(t, append(args, "--no-browser", "--apply")...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "can't write the App record")
			wantLacks(t, "stderr", res.Stderr, "registration page")
		})
	}
}

// B5: setup run again for an app left unfinished puts the key in the store
// it was going to, not the default store none of a personal account's
// repository, which would delete the only copy of the key on this computer,
// then installs the app; asked for store none, it refuses.
func TestGitHubAppSetupRunAgainFinishesInTheStoreItWasGoingTo(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		store []string
		exit  int
	}{
		{"store left out", nil, 0},
		{"store none", []string{"--key-store", "none"}, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			keyFile := w.UserKeyFile()
			fallback := keyFile + ".1"

			if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(fallback, []byte(w.Keys[0].KeyPEM), 0o600); err != nil {
				t.Fatal(err)
			}

			record := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", fallback,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true})
			w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: file\n    keys:\n", 1))
			w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

			res := w.App(t, append(append([]string{"setup", "--repo", spec.UserRepo}, tt.store...), "--no-browser", "--apply")...)
			wantExit(t, res, tt.exit)

			if tt.exit != 0 {
				wantContains(t, "stderr", res.Stderr, "--key-store none would delete")

				if got := readFile(t, fallback); got != w.Keys[0].KeyPEM {
					t.Errorf("the key isn't in %s", fallback)
				}

				wantNoRepoCreds(t, w, spec.UserRepo)

				return
			}

			if got := readFile(t, keyFile); got != w.Keys[0].KeyPEM {
				t.Errorf("the key isn't in %s", keyFile)
			}

			if _, err := os.Stat(fallback); !os.IsNotExist(err) {
				t.Errorf("%s is still there: %v", fallback, err)
			}

			apps := w.Record(t)
			if len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile {
				t.Errorf("record = %+v", apps)
			}

			wantLacks(t, "record", readFile(t, w.RecordPath()), "unfinished")
			wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
		})
	}
}

// B5: setup run again for an app it left unfinished, when deleting the key
// file it left fails after the key is in the store and the app recorded as
// finished, installs the app anyway, then exits 1 saying to delete the file.
func TestGitHubAppSetupRunAgainInstallsWhenDeletingTheKeyFileFails(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root deletes in a read-only directory")
	}

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	dir := filepath.Join(w.DataDir(), "left")
	fallback := filepath.Join(dir, "key.pem")

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fallback, []byte(w.Keys[0].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	record := spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", fallback,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true})
	w.WriteRecord(t, strings.Replace(record, "    keys:\n", "    unfinished: file\n    keys:\n", 1))
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)

	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Error(err)
		}
	})

	res := w.App(t, "setup", "--repo", spec.UserRepo, "--no-browser", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "delete it yourself", fallback,
		"Stopped part way.\nDone:\n  - store its key in key store file\n  - record the app with key store file\n", "Partly done:\n  - delete the key file")

	apps := w.Record(t)
	if len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != w.UserKeyFile() {
		t.Errorf("record = %+v", apps)
	}

	wantLacks(t, "record", readFile(t, w.RecordPath()), "unfinished")
	wantRepoCreds(t, w, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[0])
}

var waitingForKey = regexp.MustCompile(`Interrupt again to abort`)

// interruptTheExchange registers an app whose key GitHub gives only after a
// rate limit of wait seconds, interrupts while the command waits it out, and
// returns once the command says it goes on waiting.
func interruptTheExchange(t *testing.T, wait string, args ...string) (*spec.Registration, <-chan struct{}) {
	t.Helper()

	reg := spec.StartRegistration(t, spec.AppUser, "User", args...)
	answered := startTheExchange(t, reg, wait)

	if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	reg.Proc.WaitForStderr(t, waitingForKey)

	return reg, answered
}

// startTheExchange returns from GitHub to a command whose app's key GitHub
// gives only after a rate limit of wait seconds, and returns once the command
// is waiting it out, with a channel closed once the browser has its answer.
func startTheExchange(t *testing.T, reg *spec.Registration, wait string) <-chan struct{} {
	t.Helper()

	limited := make(chan struct{})
	reg.World.Fake.Fail(githubfake.Failure{
		Method: http.MethodPost, PathPrefix: "/app-manifests/", Times: 1, Status: http.StatusForbidden,
		Header: map[string]string{"Retry-After": wait}, Body: "You have exceeded a secondary rate limit.",
		OnFail: func() { close(limited) },
	})

	callback := reg.Manifest.RedirectURL + "?" + url.Values{"code": {spec.ManifestCode}, "state": {reg.Action.Query().Get("state")}}.Encode()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, callback, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	answered := make(chan struct{})

	// Not ReturnFromGitHub, which can stop the test, as only its own
	// goroutine may.
	go func() {
		defer close(answered)

		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			err = resp.Body.Close()
		}

		if err != nil {
			t.Errorf("the callback: %v", err)
		}
	}()

	select {
	case <-limited:
	case <-answered:
		t.Fatal("the callback was answered before the conversion reached GitHub")
	case <-time.After(spec.DefaultTimeout):
		t.Fatal("the conversion didn't reach GitHub")
	}

	return answered
}

func hangUp(t *testing.T, proc *spec.Process) {
	t.Helper()

	if err := proc.HangUp(); err != nil {
		t.Fatal(err)
	}
}

// wantNewKeyKept checks that the new app's key is in the user's default key
// file, and the app recorded with it, finished.
func wantNewKeyKept(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	keyFile := w.UserKeyFile()
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	apps := w.Record(t)
	if len(apps) != 1 || apps[0].ID != spec.NewAppID || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile || apps[0].Unfinished != "" {
		t.Errorf("record = %+v", apps)
	}
}

// Closing the terminal hangs up every time it can, so however many come,
// none aborts the exchange.
func TestGitHubAppCreateKeepsTheKeyWhenTheTerminalCloses(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "create", "--key-store", "file", "--apply")
	// Long enough to send the second hangup well within.
	answered := startTheExchange(t, reg, "3")

	hangUp(t, reg.Proc)
	// Past what counts as the same press of Ctrl-C.
	time.Sleep(time.Second)
	hangUp(t, reg.Proc)

	res := reg.Proc.Wait()
	<-answered

	wantExit(t, res, 0)
	wantNewKeyKept(t, reg.World)
}

func TestGitHubAppSetupKeepsTheKeyWhenTheTerminalClosesDuringTheExchange(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "setup", "--repo", spec.UserRepo, "--key-store", "file", "--apply")
	answered := startTheExchange(t, reg, "2")

	hangUp(t, reg.Proc)

	res := reg.Proc.Wait()
	<-answered

	wantExit(t, res, 1)
	wantNewKeyKept(t, reg.World)
	wantNoRepoCreds(t, reg.World, spec.UserRepo)
}

func TestGitHubAppSetupWritesTheKeyWhenTheTerminalClosesBeforeTheInstall(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppUser, "User", "setup", "--repo", spec.UserRepo, "--apply")
	reg.Register(t)
	reg.Proc.WaitForStdout(t, installMsg)

	hangUp(t, reg.Proc)

	wantExit(t, reg.Proc.Wait(), 1)

	keyFile := reg.World.UserKeyFile()
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	wantNoRepoCreds(t, reg.World, spec.UserRepo)
}

// Under nohup a hangup stops nothing.
func TestGitHubAppSetupGoesOnThroughAHangupItIsToldToIgnore(t *testing.T) {
	t.Parallel()

	w := spec.NewRegistrationWorld(t, spec.AppUser, "User")
	proc := w.StartAppIgnoringHangups(t, "setup", "--repo", spec.UserRepo, "--apply", "--no-browser")
	reg := w.PlayRegistration(t, proc)
	reg.Register(t)
	proc.WaitForStdout(t, installMsg)

	if err := proc.SignalGroup(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}

	w.Fake.Install(33, spec.AppUser, "selected", spec.UserRepo)

	wantExit(t, proc.Wait(), 0)
	wantRepoCreds(t, w, spec.UserRepo, 33, spec.NewAppSlug, spec.NewAppClientID, spec.Keys(t)[3])
}

// In a script's background job, Ctrl-C stops nothing.
func TestGitHubAppSetupGoesOnThroughAnInterruptItIsToldToIgnore(t *testing.T) {
	t.Parallel()

	w := spec.NewRegistrationWorld(t, spec.AppUser, "User")
	proc := w.StartAppIgnoringInterrupts(t, "setup", "--repo", spec.UserRepo, "--apply", "--no-browser")
	reg := w.PlayRegistration(t, proc)
	reg.Register(t)
	proc.WaitForStdout(t, installMsg)

	if err := proc.SignalGroup(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	w.Fake.Install(33, spec.AppUser, "selected", spec.UserRepo)

	wantExit(t, proc.Wait(), 0)
	wantRepoCreds(t, w, spec.UserRepo, 33, spec.NewAppSlug, spec.NewAppClientID, spec.Keys(t)[3])
}

func TestGitHubAppCreateKeepsTheKeyThroughOneInterrupt(t *testing.T) {
	t.Parallel()

	reg, answered := interruptTheExchange(t, "2", "create", "--key-store", "file", "--apply")

	res := reg.Proc.Wait()
	<-answered

	wantExit(t, res, 0)
	wantLacks(t, "stderr", res.Stderr, "failed", "Finish putting the key")

	keyFile := reg.World.UserKeyFile()
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	if _, err := os.Stat(keyFile + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the key has a second copy: %v", err)
	}

	apps := reg.World.Record(t)
	if len(apps) != 1 || apps[0].ID != spec.NewAppID || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile || apps[0].Unfinished != "" {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppCreateAbortsOnASecondInterrupt(t *testing.T) {
	t.Parallel()

	reg, answered := interruptTheExchange(t, "50", "create", "--key-store", "file", "--apply")

	// A press of its own, not the first one arriving twice.
	time.Sleep(time.Second)

	if err := reg.Proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := reg.Proc.Wait()
	<-answered

	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "GitHub may have registered the app", "/settings/apps")

	if apps := reg.World.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestGitHubAppSetupStopsBeforeInstallingAfterAnInterruptDuringTheExchange(t *testing.T) {
	t.Parallel()

	reg, answered := interruptTheExchange(t, "2", "setup", "--repo", spec.UserRepo, "--key-store", "file", "--apply")

	res := reg.Proc.Wait()
	<-answered

	wantExit(t, res, 1)

	keyFile := reg.World.UserKeyFile()
	if got := readFile(t, keyFile); got != spec.Keys(t)[3].KeyPEM {
		t.Errorf("the key isn't in %s", keyFile)
	}

	apps := reg.World.Record(t)
	if len(apps) != 1 || apps[0].KeyStore != "file" || apps[0].KeyFile != keyFile || apps[0].Unfinished != "" {
		t.Errorf("record = %+v", apps)
	}

	wantContains(t, "stderr", res.Stderr, "Not done:\n  - install the app on "+spec.UserRepo,
		"checkmuxer github app install --repo "+spec.UserRepo+" --apply", "interrupted, so the app isn't installed")
	wantNoRepoCreds(t, reg.World, spec.UserRepo)
}

var (
	waitingForKeyring = regexp.MustCompile(`still waiting for the system keyring`)
	stoppedWaiting    = regexp.MustCompile(`stopped waiting for the system keyring after a second interrupt`)
)

// G13: a second Ctrl-C isn't swallowed. A keyring that never answers, as one
// with its unlock prompt open, can't be interrupted otherwise.
func TestGitHubAppASecondInterruptEndsAWaitForTheKeyring(t *testing.T) {
	t.Parallel()
	skipWithoutDBusKeyring(t)

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	asked := silentKeyring(t, w)

	p := w.StartApp(t, "create", "--key-store", "keyring", "--no-browser", "--apply")

	select {
	case <-asked:
	case <-time.After(spec.DefaultTimeout):
		t.Fatal("the keyring was never asked")
	}

	if err := p.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	p.WaitForStderr(t, waitingForKeyring)

	if err := p.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	p.WaitForStderr(t, stoppedWaiting)

	res := p.Wait()
	wantExit(t, res, 1)
	wantLacks(t, "stderr", res.Stderr, "http://127.0.0.1:", "--key-store")
}

// silentKeyring makes w's session bus one that takes a connection and never
// answers, and says when something connects.
func silentKeyring(t *testing.T, w *spec.AppWorld) <-chan struct{} {
	t.Helper()

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	host, port, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	asked := make(chan struct{}, 1)

	var conns []net.Conn

	done := make(chan struct{})

	go func() {
		defer close(done)

		for {
			c, err := l.Accept()
			if err != nil {
				return
			}

			conns = append(conns, c)

			select {
			case asked <- struct{}{}:
			default:
			}
		}
	}()

	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}

		<-done

		for _, c := range conns {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		}
	})

	w.Env["DBUS_SESSION_BUS_ADDRESS"] = "tcp:host=" + host + ",port=" + port

	return asked
}

const noKeyring = "no working keyring"

// skipWithoutDBusKeyring skips a test that breaks the keyring through its
// D-Bus address, which macOS's keychain doesn't have.
func skipWithoutDBusKeyring(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "darwin" {
		t.Skip("macOS's keychain isn't reached over D-Bus")
	}
}
