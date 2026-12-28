package cli_test

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// unfinishedRecord is the App record of an app that create registered for
// owner, left with its key in keyFile and not yet in store.
func unfinishedRecord(owner, ownerType, store, keyFile string, keys ...spec.KeyRecord) string {
	id, slug, clientID := int64(spec.UserAppID), spec.UserAppSlug, spec.UserAppClientID
	if owner == spec.AppOrg {
		id, slug, clientID = spec.OrgAppID, spec.OrgAppSlug, spec.OrgAppClientID
	}

	return strings.Replace(spec.AppRecord(owner, ownerType, id, slug, clientID, "file", keyFile, keys...),
		"    keys:\n", "    unfinished: "+store+"\n    keys:\n", 1)
}

// unfinishedOrgApp is a world where create left the organization's app
// unfinished, for store org, and returns its key's file and fingerprint.
func unfinishedOrgApp(t *testing.T, holders ...string) (w *spec.AppWorld, keyFile, fp string) {
	t.Helper()

	w = spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile = w.WriteKey(t, "fallback.pem", w.Keys[1])
	fp = spec.Fingerprint(t, w.Keys[1])
	w.WriteRecord(t, unfinishedRecord(spec.AppOrg, "organization", "org", keyFile,
		spec.KeyRecord{FP: fp, Stored: true, Holders: holders}))

	return w, keyFile, fp
}

func unfinishedUserApp(t *testing.T) (w *spec.AppWorld, keyFile string) {
	t.Helper()

	w = spec.NewAppWorld(t, spec.WorldOptions{})
	keyFile = w.WriteKey(t, "fallback.pem", w.Keys[0])
	w.WriteRecord(t, unfinishedRecord(spec.AppUser, "user", "file", keyFile,
		spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true}))

	return w, keyFile
}

func readRecordText(t *testing.T, w *spec.AppWorld) string {
	t.Helper()

	data, err := os.ReadFile(w.RecordPath())
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func wantNoAppChanges(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	if c := w.Changes(); len(c) != 0 {
		t.Errorf("changed GitHub: %+v", c)
	}
}

func TestAppCreateStopsWithoutALoginForTheHost(t *testing.T) {
	t.Parallel()

	for _, cmd := range []string{"create", "delete"} {
		w := spec.NewAppWorld(t, spec.WorldOptions{})
		w.Env["CHECKMUXER_SPEC_GH_HOSTS"] = "other.example"

		res := w.App(t, cmd, "--apply")
		wantExit(t, res, 1)
		wantContains(t, cmd+"'s stderr", res.Stderr, spec.AppHost)
		wantNoAppChanges(t, w)
	}
}

func TestAppCreateForAUserDefaultsToTheKeyringWhichMustWork(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})

	res := w.App(t, "create", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "pick another key store with --key-store")
	wantLacks(t, "stderr", res.Stderr, "registration page")
}

func TestAppCreateDryRunNamesTheAppGiven(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})

	res := w.App(t, "create", "--name", "my-app", "--key-store", "file")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, `"name": "my-app"`)
	wantLacks(t, "stdout", res.Stdout, "<random>")
}

func TestAppCreateDryRunOfFinishingChangesNothing(t *testing.T) {
	t.Parallel()

	w, keyFile := unfinishedUserApp(t)
	before := readRecordText(t, w)

	res := w.App(t, "create", "--key-file", w.DataDir()+"/elsewhere.pem")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "Would finish creating", "Nothing was changed")

	if after := readRecordText(t, w); after != before {
		t.Errorf("record = %s", after)
	}

	if _, err := os.Stat(keyFile); err != nil {
		t.Error(err)
	}
}

func TestAppCreateFinishingKeepsAKeyFileThatIsTheStore(t *testing.T) {
	t.Parallel()

	w, keyFile := unfinishedUserApp(t)

	res := w.App(t, "create", "--key-file", keyFile, "--apply")
	wantExit(t, res, 0)
	wantLacks(t, "stdout", res.Stdout, "delete the key file")

	if _, err := os.Stat(keyFile); err != nil {
		t.Error(err)
	}

	apps := w.Record(t)
	if len(apps) != 1 || apps[0].Unfinished != "" || apps[0].KeyFile != keyFile || !apps[0].Keys[0].Stored {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppCreateFinishingRefusesAKeyFileOthersCanRead(t *testing.T) {
	t.Parallel()

	w, keyFile := unfinishedUserApp(t)
	// Readable by others, which is what is refused.
	if err := os.Chmod(keyFile, 0o644); err != nil { //nolint:gosec // The mode under test.
		t.Fatal(err)
	}

	res := w.App(t, "create", "--key-file", keyFile, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "others can read it", "chmod 600")

	if apps := w.Record(t); apps[0].Unfinished != "file" {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppCreateFinishingNeedsTheKeyTheRecordNames(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		spoil func(t *testing.T, w *spec.AppWorld, keyFile string)
		want  string
	}{
		{"the file gone", func(t *testing.T, _ *spec.AppWorld, keyFile string) {
			t.Helper()

			if err := os.Remove(keyFile); err != nil {
				t.Fatal(err)
			}
		}, "can't read the key create left"},
		{"another key in it", func(t *testing.T, w *spec.AppWorld, _ string) {
			t.Helper()
			w.WriteKey(t, "fallback.pem", w.Keys[2])
		}, "which the App record doesn't name"},
		{"no key recorded", func(t *testing.T, w *spec.AppWorld, keyFile string) {
			t.Helper()
			w.WriteRecord(t, unfinishedRecord(spec.AppUser, "user", "file", keyFile))
		}, "which the App record doesn't name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w, keyFile := unfinishedUserApp(t)
			tt.spoil(t, w, keyFile)

			res := w.App(t, "create", "--key-file", w.DataDir()+"/new.pem", "--apply")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.want)

			if _, err := os.Stat(w.DataDir() + "/new.pem"); err == nil {
				t.Error("wrote a key file")
			}
		})
	}
}

func TestAppCreateFinishingWritesOverOnlyWhatItWasPutting(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		// holders are the record's holders of the key.
		holders []string
		secret  bool
		vars    map[string]string
		args    []string
		refused bool
	}{
		{"its own secret and one variable", []string{spec.AppOrg}, true, map[string]string{spec.VarSlug: spec.OrgAppSlug}, nil, false},
		{"a secret the record doesn't name", nil, true, nil, nil, true},
		{"a secret and no key recorded", nil, true, nil, []string{"no key"}, true},
		{"another app's variable", []string{spec.AppOrg}, true, map[string]string{spec.VarSlug: "another-app"}, nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w, keyFile, fp := unfinishedOrgApp(t, tt.holders...)

			args := tt.args
			if slices.Equal(args, []string{"no key"}) {
				args = nil
				w.WriteRecord(t, unfinishedRecord(spec.AppOrg, "organization", "org", keyFile))
			}

			if tt.secret {
				w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected"})
			}

			for name, v := range tt.vars {
				w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "selected"})
			}

			res := w.App(t, append([]string{"create", "--owner", spec.AppOrg, "--apply"}, args...)...)

			if tt.refused {
				wantExit(t, res, 1)
				wantContains(t, "stderr", res.Stderr, "which --key-store org would write over")
				wantNoAppChanges(t, w)

				return
			}

			wantExit(t, res, 0)

			if v, ok := w.Fake.OrgVariable(spec.AppOrg, spec.VarFingerprint); !ok || v.Value != fp {
				t.Errorf("fingerprint variable = %+v, %v", v, ok)
			}

			if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
				t.Errorf("the key file is still there: %v", err)
			}
		})
	}
}

// Complete credentials are the app's whichever store it was unfinished in,
// and partial ones only in the store that was being finished.
func TestAppCreateFinishingInTheOrganizationFromAnotherStore(t *testing.T) {
	t.Parallel()

	w, keyFile, fp := unfinishedOrgApp(t, spec.AppOrg)
	w.WriteRecord(t, unfinishedRecord(spec.AppOrg, "organization", "file", keyFile,
		spec.KeyRecord{FP: fp, Stored: true, Holders: []string{spec.AppOrg}}))
	w.Fake.SetOrgSecret(spec.AppOrg, spec.SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected"})

	res := w.App(t, "create", "--owner", spec.AppOrg, "--key-store", "org", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "which --key-store org would write over")
	wantNoAppChanges(t, w)
}

func TestAppCreateFinishingRecordsAHolderOnlyWhenTheSecretWasSet(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name, path string
		method     string
		holds      bool
	}{
		{"the secret fails", "/orgs/" + spec.AppOrg + "/actions/secrets/" + spec.SecretKey, http.MethodPut, false},
		{"a variable fails", "/orgs/" + spec.AppOrg + "/actions/variables", http.MethodPost, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w, keyFile, _ := unfinishedOrgApp(t)
			w.Fake.Fail(githubfake.Failure{Method: tt.method, Path: tt.path, Times: 1, Status: http.StatusConflict, Body: "no"})

			res := w.App(t, "create", "--owner", spec.AppOrg, "--apply")
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "so it is still in "+keyFile)

			apps := w.Record(t)
			if len(apps) != 1 || apps[0].Unfinished != "org" || (len(apps[0].Keys[0].Holders) == 1) != tt.holds {
				t.Errorf("record = %+v", apps)
			}

			wantExit(t, w.App(t, "create", "--owner", spec.AppOrg, "--apply"), 0)

			if apps := w.Record(t); apps[0].Unfinished != "" || apps[0].KeyStore != "org" {
				t.Errorf("record = %+v", apps)
			}
		})
	}
}

func TestAppCreateSendsAnOrganizationToItsOwnAppsPage(t *testing.T) {
	t.Parallel()

	w := spec.NewRegistrationWorldWith(t, spec.AppOrg, "Organization", func(m *githubfake.ManifestApp) { m.PEM = "not a key" })

	res := w.StartRegistration(t, "create", "--owner", spec.AppOrg, "--no-browser", "--apply").Finish(t)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.AppServer+"/organizations/"+spec.AppOrg+"/settings/apps")

	if apps := w.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppCreateSaysToGenerateANewKeyWhenItCanBeStoredNowhere(t *testing.T) {
	t.Parallel()

	reg := spec.StartRegistration(t, spec.AppOrg, "Organization", "create", "--owner", spec.AppOrg, "--apply")
	reg.World.Fake.Fail(githubfake.Failure{Method: http.MethodPut, PathPrefix: "/orgs/", Times: 1, Status: http.StatusBadGateway, Body: "no"})

	// A file where the keys' directory would go.
	if err := os.WriteFile(filepath.Join(reg.World.DataDir(), "keys"), nil, fs.FileMode(0o600)); err != nil {
		t.Fatal(err)
	}

	res := reg.Finish(t)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "so did writing it to a file", "generate a new key on", "key_pairs")

	if apps := reg.World.Record(t); len(apps) != 0 {
		t.Errorf("record = %+v", apps)
	}
}
