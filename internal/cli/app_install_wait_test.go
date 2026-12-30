package cli_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

var waitingForKey = regexp.MustCompile(`Waiting for the key's download`)

// downloadKey saves key as the browser does, under the app slug's name.
func downloadKey(t *testing.T, w *spec.AppWorld, slug string, key spec.App) {
	t.Helper()

	path := filepath.Join(w.Downloads(), slug+".2026-12-19.private-key.pem")
	partial := path + ".part"
	if err := os.WriteFile(partial, []byte(key.KeyPEM), 0o644); err != nil { //nolint:gosec // As the browser writes it.
		t.Fatal(err)
	}

	if err := os.Rename(partial, path); err != nil {
		t.Fatal(err)
	}
}

// runWithKey runs args, and downloads key when the command waits for it.
func runWithKey(t *testing.T, w *spec.AppWorld, slug string, key spec.App, args ...string) spec.Result {
	t.Helper()

	proc := w.StartApp(t, args...)
	proc.WaitForStdout(t, waitingForKey)
	downloadKey(t, w, slug, key)

	return proc.Wait()
}

// wantNamedKeyFile checks that the key file the command to finish with names
// is there.
func wantNamedKeyFile(t *testing.T, stderr string) {
	t.Helper()

	named := regexp.MustCompile(`--import-key-file (\S+)`).FindStringSubmatch(stderr)
	if named == nil {
		t.Fatalf("no key file named:\n%s", stderr)
	}

	if _, err := os.Stat(strings.Trim(named[1], "'`")); err != nil {
		t.Errorf("the key file named: %v", err)
	}
}

// wantNoDownload checks that the downloaded key is gone from the downloads.
func wantNoDownload(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	if left, err := filepath.Glob(filepath.Join(w.Downloads(), "*.pem")); err != nil || len(left) != 0 {
		t.Errorf("downloads left: %v, %v", left, err)
	}
}

func failChange(w *spec.AppWorld, method, prefix string, after int) {
	w.Fake.Fail(githubfake.Failure{
		Method: method, PathPrefix: prefix, After: after, Times: 100, Status: http.StatusInternalServerError, Body: "broken change",
	})
}

func TestAppInstallRepoWithANewKey(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name           string
		setup          func(t *testing.T, w *spec.AppWorld)
		exit           int
		stdout, stderr []string
		check          func(t *testing.T, w *spec.AppWorld)
	}{
		{
			name: "installed already",
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				w.UserAppFileStore(t)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
			},
			stdout: []string{"is installed on " + spec.UserRepo + " already", "from source new"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if sec, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); sec != w.Keys[2].KeyPEM {
					t.Error("the secret doesn't hold the new key")
				}

				if fp, _ := w.Fake.RepoVariable(spec.UserRepo, spec.VarFingerprint); fp != spec.Fingerprint(t, w.Keys[2]) {
					t.Errorf("the fingerprint variable = %q", fp)
				}

				wantHolders(t, w, spec.Fingerprint(t, w.Keys[2]), spec.UserRepo)
				wantNoDownload(t, w)
			},
		},
		{
			name: "secret set but not its variables",
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				w.UserAppFileStore(t)
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
				failChange(w, http.MethodPost, "/repos/"+spec.UserRepo+"/actions/variables", 3)
				t.Cleanup(func() {
					if sec, _ := w.Fake.RepoSecret(spec.UserRepo, spec.SecretKey); sec != w.Keys[2].KeyPEM {
						t.Error("the secret doesn't hold the new key")
					}
				})
			},
			exit:   1,
			stderr: []string{"finish with `", "install --repo " + spec.UserRepo + " --import-key-file ", "broken change"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[2]), spec.UserRepo)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			tt.setup(t, w)

			res := runWithKey(t, w, spec.UserAppSlug, w.Keys[2], installRepo(spec.UserRepo, "--key-source", "new", "--apply")...)
			wantExit(t, res, tt.exit)
			wantContains(t, "stdout", res.Stdout, tt.stdout...)
			wantContains(t, "stderr", res.Stderr, tt.stderr...)

			if tt.check != nil {
				tt.check(t, w)
			}

			if tt.exit != 0 {
				wantNamedKeyFile(t, res.Stderr)
			}
		})
	}
}

func TestAppInstallStopsWaitingForANewKey(t *testing.T) {
	t.Parallel()

	for _, target := range [][]string{installRepo(spec.OrgRepo), {"install", "--org", spec.AppOrg, "--no-browser"}} {
		args := slices.Concat(target, []string{"--key-source", "new", "--apply"})

		t.Run("interrupted "+target[1], func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			storeApp(t, w, spec.AppOrg, "none", "")
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

			proc := w.StartApp(t, args...)
			proc.WaitForStdout(t, waitingForKey)

			if err := proc.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}

			res := proc.Wait()
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "waiting for the private key", "; nothing was set on "+target[2])
			wantSaidOnce(t, res.Stderr)
			wantNoAppChanges(t, w)
		})

		t.Run("a download directory that is a file "+target[1], func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			storeApp(t, w, spec.AppOrg, "none", "")
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
			w.Env["XDG_DOWNLOAD_DIR"] = w.WriteKey(t, "downloads", w.Keys[0])

			res := w.App(t, args...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "not a directory")
			wantNoAppChanges(t, w)
		})
	}
}

func TestAppInstallOrgWithAKey(t *testing.T) {
	t.Parallel()

	install := []string{"install", "--org", spec.AppOrg, "--no-browser", "--apply"}
	secretPath := "/orgs/" + spec.AppOrg + "/actions/secrets/" + spec.SecretKey
	varPath := "/orgs/" + spec.AppOrg + "/actions/variables"
	// stale is an organization whose fingerprint variable names another key
	// than the file given.
	stale := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		storeApp(t, w, spec.AppOrg, "none", "")
		w.SetOrgCreds(t)
		w.Fake.SetOrgVariable(spec.AppOrg, spec.VarFingerprint, githubfake.OrgItem{Value: "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Visibility: "all"})
		w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	}

	for _, tt := range []struct {
		name           string
		setup          func(t *testing.T, w *spec.AppWorld)
		args           []string
		exit           int
		stdout, stderr []string
		check          func(t *testing.T, w *spec.AppWorld)
	}{
		{
			name: "a secret written over without --force", setup: stale, exit: 1,
			stderr: []string{"has the app's secret already, with the key SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "give --force"},
			check:  wantNoAppChanges,
		},
		{
			name: "a stale fingerprint goes first", setup: stale, args: []string{"--force"},
			stdout: []string{"Installed the app " + spec.OrgAppSlug + " on " + spec.AppOrg + " as a whole"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				changes := w.Changes()
				deleted := slices.IndexFunc(changes, func(r githubfake.Request) bool {
					return r.Method == http.MethodDelete && r.Path == varPath+"/"+spec.VarFingerprint
				})
				put := slices.IndexFunc(changes, func(r githubfake.Request) bool {
					return r.Method == http.MethodPut && r.Path == secretPath
				})

				if deleted < 0 || put < deleted {
					t.Errorf("changes = %+v", changes)
				}

				if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); !ok || v.Value != spec.Fingerprint(t, w.Keys[1]) {
					t.Errorf("the fingerprint variable = %q, %v", v.Value, ok)
				}
			},
		},
		{
			name: "a stale fingerprint that can't be deleted", args: []string{"--force"}, exit: 1,
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				stale(t, w)
				failChange(w, http.MethodDelete, varPath+"/"+spec.VarFingerprint, 0)
			},
			stderr: []string{"broken change"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				for _, r := range w.Changes() {
					if r.Method != http.MethodDelete {
						t.Errorf("changed GitHub after the failed delete: %s %s", r.Method, r.Path)
					}
				}
			},
		},
		{
			name: "no secret after the stale fingerprint went", args: []string{"--force"}, exit: 1,
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				stale(t, w)
				failChange(w, http.MethodPut, secretPath, 0)
			},
			stderr: []string{"broken change", "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); ok {
					t.Errorf("the fingerprint variable is still %q", v.Value)
				}

				wantHolders(t, w, "SHA256:oldAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", spec.AppOrg)
			},
		},
		{
			name: "a secret set but not its variables", exit: 1,
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				storeApp(t, w, spec.AppOrg, "none", "")
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
				failChange(w, http.MethodPost, varPath, 0)
			},
			stderr: []string{"secret holds the key", "run this again", "broken change"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[1]), spec.AppOrg)
			},
		},
		{
			name: "installed on selected repositories",
			setup: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()
				storeApp(t, w, spec.AppOrg, "none", "")
				w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)
			},
			stderr: []string{"the installation is on selected repositories only", "change it to all repositories"},
			check: func(t *testing.T, w *spec.AppWorld) {
				t.Helper()

				if sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok || sec.Value != w.Keys[1].KeyPEM || sec.Visibility != "all" {
					t.Errorf("the organization's secret = %v, %v", sec.Visibility, ok)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			tt.setup(t, w)
			keyFile := w.WriteKey(t, "org.pem", w.Keys[1])

			res := w.App(t, append(append(install, "--import-key-file", keyFile), tt.args...)...)
			wantExit(t, res, tt.exit)
			wantContains(t, "stdout", res.Stdout, tt.stdout...)
			wantContains(t, "stderr", res.Stderr, tt.stderr...)

			_, err := os.Stat(keyFile)
			if (tt.exit == 0) != os.IsNotExist(err) {
				t.Errorf("the key file, after exit %d: %v", tt.exit, err)
			}

			if tt.check != nil {
				tt.check(t, w)
			}
		})
	}
}

func TestAppInstallOrgWithItsStoredKeyFile(t *testing.T) {
	t.Parallel()

	w, keyFile := orgFileApp(t)

	res := w.App(t, "install", "--org", spec.AppOrg, "--import-key-file", keyFile, "--apply", "--no-browser")
	wantExit(t, res, 0)

	if _, err := os.Stat(keyFile); err != nil {
		t.Errorf("the stored key: %v", err)
	}

	// Run again with another key source, only the variables are written.
	changes := len(w.Changes())
	res = w.App(t, "install", "--org", spec.AppOrg, "--apply", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "is installed on "+spec.AppOrg+" already", "as a whole")

	for _, r := range w.Changes()[changes:] {
		if r.Method != http.MethodPatch || !strings.HasPrefix(r.Path, "/orgs/"+spec.AppOrg+"/actions/variables/") {
			t.Errorf("changed GitHub again: %s %s", r.Method, r.Path)
		}
	}

	if sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey); !ok || sec.Visibility != "all" {
		t.Errorf("the organization's secret = %v, %v", sec.Visibility, ok)
	}
}

func TestAppInstallOrgWithANewKey(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		fail   string
		exit   int
		stderr []string
	}{
		{name: "set", exit: 0},
		{name: "no variables", fail: "/orgs/" + spec.AppOrg + "/actions/variables", exit: 1, stderr: []string{"finish with `", "install --org " + spec.AppOrg + " --import-key-file "}},
		{name: "no secret", fail: "/orgs/" + spec.AppOrg + "/actions/secrets/", exit: 1, stderr: []string{"broken change"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w, _ := orgFileApp(t)
			w.Fake.AddAppKey(spec.OrgAppID, &w.Keys[3].Key.PublicKey)

			if tt.fail != "" {
				method := http.MethodPost
				if tt.name == "no secret" {
					method = http.MethodPut
				}

				failChange(w, method, tt.fail, 0)
			}

			res := runWithKey(t, w, spec.OrgAppSlug, w.Keys[3], "install", "--org", spec.AppOrg, "--key-source", "new", "--apply", "--no-browser")
			wantExit(t, res, tt.exit)
			wantContains(t, "stderr", res.Stderr, tt.stderr...)

			switch tt.name {
			case "set":
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[3]), spec.AppOrg)
				wantNoDownload(t, w)
			case "no variables":
				wantHolders(t, w, spec.Fingerprint(t, w.Keys[3]), spec.AppOrg)
				wantNamedKeyFile(t, res.Stderr)
			}

			sec, ok := w.Fake.OrgSecret(spec.AppOrg, spec.SecretKey)
			if ok == (tt.name == "no secret") || ok && sec.Value != w.Keys[3].KeyPEM {
				t.Errorf("the organization has a secret: %v, the new key: %v", ok, sec.Value == w.Keys[3].KeyPEM)
			}

			if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); tt.exit == 0 && (!ok || v.Value != spec.Fingerprint(t, w.Keys[3])) {
				t.Errorf("the fingerprint variable = %q, %v", v.Value, ok)
			}
		})
	}
}

func TestAppInstallNamesTheDownloadedKeyToFinishWith(t *testing.T) {
	t.Parallel()

	// The stored key's GET /app goes through, and the new key's fails.
	unchecked := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.UserAppFileStore(t)
		w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
		failGet(w, "/app", http.StatusInternalServerError, 1)
	}
	unrecorded := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
		failChange(w, http.MethodPost, "/repos/"+spec.UserRepo+"/actions/variables", 0)
	}

	for _, tt := range []struct {
		name  string
		setup func(t *testing.T, w *spec.AppWorld)
		args  []string
		want  []string
	}{
		{name: "the key can't be checked", setup: unchecked, want: []string{"finish with `", "--import-key-file "}},
		{
			name: "the app is only named by a flag", setup: unrecorded,
			args: []string{"--client-id", spec.UserAppClientID},
			want: []string{"--import-key-file ", "--client-id " + spec.UserAppClientID},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			tt.setup(t, w)

			args := append(installRepo(spec.UserRepo, "--key-source", "new", "--apply"), tt.args...)
			res := runWithKey(t, w, spec.UserAppSlug, w.Keys[2], args...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want...)
			wantNamedKeyFile(t, res.Stderr)
		})
	}
}

func TestAppInstallOrgDoesNotNameARefusedKeyToFinishWith(t *testing.T) {
	t.Parallel()

	w, _ := orgFileApp(t)

	res := runWithKey(t, w, spec.OrgAppSlug, w.Keys[0], "install", "--org", spec.AppOrg, "--key-source", "new", "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantLacks(t, "stderr", res.Stderr, "finish with")
}

func TestAppInstallOrgOnFreeWithRepositoriesThatCannotBeListed(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.WriteRecord(t, spec.AppRecord(spec.FreeOrg, "organization", spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID, "none", ""))
	failGet(w, "/orgs/"+spec.FreeOrg+"/repos", http.StatusInternalServerError, 0)

	res := w.App(t, "install", "--org", spec.FreeOrg, "--key-source", "new", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stderr", res.Stderr, "is on GitHub Free, where its secrets and variables reach its public repositories only")
	wantLacks(t, "stderr", res.Stderr, "won't get them")
}

// The check before the wait says the app isn't installed, so the command
// polls, and finds it.
func TestAppInstallPolls(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		args   []string
		path   string
		stderr string
	}{
		{"organization", []string{"install", "--org", spec.AppOrg}, "/orgs/" + spec.AppOrg + "/installation", "selected repositories only, so only those can get tokens"},
		{"repository", []string{"install", "--repo", spec.OrgRepo, "--key-source", "record"}, "/repos/" + spec.OrgRepo + "/installation", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w, _ := orgFileApp(t)
			w.Fake.Uninstall(spec.OrgAppID)
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: tt.path, Times: 1, Status: http.StatusNotFound})

			res := w.App(t, append(tt.args, "--apply", "--no-browser")...)
			wantExit(t, res, 0)
			wantContains(t, "stdout", res.Stdout, "The app is installed: installation ", "selected repositories.")
			wantContains(t, "stderr", res.Stderr, tt.stderr)
		})
	}
}

// The test below, of x-poll-interval, proves nothing unless the checkmuxer built
// here polls sooner than it waits.
func TestAppInstallPollsSoonInTheBuiltCheckmuxer(t *testing.T) {
	t.Parallel()

	w, _ := orgFileApp(t)
	w.Fake.Uninstall(spec.OrgAppID)
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "selected", spec.OrgRepo)

	// The check before the wait and 20 polls fail, so there are 20 waits, which
	// take 10s or more at the 500ms that test sleeps.
	w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: "/repos/" + spec.OrgRepo + "/installation", Times: 21, Status: http.StatusNotFound})

	start := time.Now()
	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "record", "--apply", "--no-browser")
	wantExit(t, res, 0)

	if took := time.Since(start); took >= 10*time.Second {
		t.Errorf("took %v", took)
	}
}

// A poll waits for the longer of the default interval and x-poll-interval, and
// an interrupt ends it.
func TestAppInstallPollIntervalAndInterrupt(t *testing.T) {
	t.Parallel()

	w, _ := orgFileApp(t)
	w.Fake.Uninstall(spec.OrgAppID)

	path := "/repos/" + spec.OrgRepo + "/installation"
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: path, Times: 100, Status: http.StatusNotFound, Header: map[string]string{"X-Poll-Interval": "3600"},
	})

	proc := w.StartApp(t, "install", "--repo", spec.OrgRepo, "--key-source", "record", "--apply", "--no-browser")
	proc.WaitForStdout(t, installMsg)

	// The check before the wait, then the first poll.
	polls := func() (n int) {
		for _, r := range w.Fake.Requests() {
			if r.Path == path {
				n++
			}
		}

		return n
	}
	for deadline := time.Now().Add(spec.DefaultTimeout); polls() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never polled")
		}
	}

	// Several times the 100ms that the checkmuxer built here would wait without
	// the header.
	time.Sleep(500 * time.Millisecond)

	if err := proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	res := proc.Wait()
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "waiting for the installation", "nothing was set on "+spec.OrgRepo)
	wantNoAppChanges(t, w)

	if n := polls(); n != 2 {
		t.Errorf("polled %d times", n-1)
	}
}

// An app known by its client id alone gets its id from the new key, so the
// refusal of the other variable's id comes once the key is made.
func TestAppInstallRefusesAGeneratedKeysAppThatTheIDVariableDoesNotName(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		target []string
		slug   string
		client string
		key    int
	}{
		{[]string{"--repo", spec.UserRepo}, spec.UserAppSlug, spec.UserAppClientID, 2},
		{[]string{"--org", spec.AppOrg}, spec.OrgAppSlug, spec.OrgAppClientID, 3},
	} {
		t.Run(tt.target[0], func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			w.Env = w.Env.With("CHECKMUXER_APP_CLIENT_ID", tt.client, "CHECKMUXER_APP_ID", "999")

			if tt.target[0] == "--org" {
				w.Fake.AddAppKey(spec.OrgAppID, &w.Keys[3].Key.PublicKey)
			}

			args := append([]string{"install", "--key-source", "new", "--apply", "--no-browser"}, tt.target...)
			res := runWithKey(t, w, tt.slug, w.Keys[tt.key], args...)

			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "CHECKMUXER_APP_ID", "delete the key "+spec.Fingerprint(t, w.Keys[tt.key]))
			wantLacks(t, "stderr", res.Stderr, "finish with")
			if got := w.Changes(); len(got) != 0 {
				t.Errorf("changes: %v", got)
			}
		})
	}
}

// With no slug the key is generated from the list of apps, so the action names
// the app: one known only by App ID has no client id to name it by.
func TestAppInstallNamesAnAppKnownByIDWhenGeneratingItsKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", spec.UserRepo)
	id := strconv.FormatInt(spec.UserAppID, 10)

	res := runWithKey(t, w, spec.UserAppSlug, w.Keys[0], "install", "--repo", spec.UserRepo, "--key-source", "new", "--id", id, "--no-browser", "--apply")

	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Required user action: pick the app with the App ID "+id+" there, and generate a private key on its page.\n")
}
