package cli_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// Only the action says "there": openPage adds none of its own. Cases with a nil
// apply wait on the user, so only their dry run is checked here.
func TestAppOpenPageSaysWhereOnce(t *testing.T) {
	t.Parallel()

	userApp := func(installedOn ...string) func(t *testing.T, w *spec.AppWorld) {
		return func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			w.UserAppFileStore(t)

			if len(installedOn) > 0 {
				w.Fake.Install(spec.UserAppID, spec.AppUser, "selected", installedOn...)
			}
		}
	}

	repoKey := func(selection string, repos ...string) func(t *testing.T, w *spec.AppWorld) {
		return func(t *testing.T, w *spec.AppWorld) {
			t.Helper()
			keyFile := w.UserAppFileStore(t)
			w.WriteRecord(t, spec.AppRecord(spec.AppUser, "user", spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, "file", keyFile,
				spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[0]), Stored: true}, spec.KeyRecord{FP: spec.Fingerprint(t, w.Keys[2])}))
			w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[2])
			w.Fake.Install(spec.UserAppID, spec.AppUser, selection, repos...)
		}
	}

	orgApp := func(t *testing.T, w *spec.AppWorld) {
		t.Helper()
		w.OrgAppOrgStore(t)
		w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")
	}

	uninstall := []string{"uninstall", "--repo", spec.UserRepo}

	for name, tt := range map[string]struct {
		setup func(t *testing.T, w *spec.AppWorld)
		args  []string
		// dry is what the dry run says the user is to do, and apply what
		// --apply says, where it can be run to the end.
		dry, apply []string
	}{
		"remove the repository": {
			repoKey("selected", spec.UserRepo, spec.UserSite), uninstall,
			[]string{"remove octo-user/tools from it there", "delete the key FP there"},
			[]string{"remove octo-user/tools from it there.", "delete the key FP there."},
		},
		"select repositories": {
			repoKey("all"), uninstall,
			[]string{`switch it there to "Only select repositories" without octo-user/tools`},
			[]string{`switch it there to "Only select repositories" without octo-user/tools.`},
		},
		"uninstall from the organization": {
			orgApp, []string{"uninstall", "--org", spec.AppOrg},
			[]string{"uninstall it there"},
			[]string{"uninstall it there."},
		},
		"delete the app": {
			userApp(), []string{"delete"},
			[]string{"delete the app there, since no API does; that also uninstalls it everywhere"},
			nil,
		},
		"generate a key": {
			userApp(spec.UserRepo), []string{"install", "--repo", spec.UserRepo, "--key-source", "new"},
			[]string{"generate a private key there"},
			nil,
		},
		"generate a key for an app known by client id": {
			nil, []string{"install", "--repo", spec.UserRepo, "--key-source", "new", "--client-id", spec.UserAppClientID},
			[]string{"pick the app " + spec.UserAppClientID + " there, and generate a private key on its page"},
			nil,
		},
		"generate a key for an app known by id": {
			nil, []string{"install", "--repo", spec.UserRepo, "--key-source", "new", "--id", strconv.FormatInt(spec.UserAppID, 10)},
			[]string{"pick the app with the App ID " + strconv.FormatInt(spec.UserAppID, 10) + " there, and generate a private key on its page"},
			nil,
		},
		"install the app": {
			userApp(), []string{"install", "--repo", spec.UserRepo},
			[]string{`install it there, on octo-user/tools, with "Only select repositories" and octo-user/tools picked`},
			nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			if tt.setup != nil {
				tt.setup(t, w)
			}

			fp := strings.NewReplacer("FP", spec.Fingerprint(t, w.Keys[2]))

			res := w.App(t, append(tt.args, "--no-browser")...)
			wantExit(t, res, 0)

			for _, action := range tt.dry {
				wantContains(t, "stdout", res.Stdout, ", for you to "+fp.Replace(action)+": "+spec.AppServer+"/")
			}

			if tt.apply == nil {
				return
			}

			res = w.App(t, append(tt.args, "--no-browser", "--apply")...)
			wantExit(t, res, 0)

			for _, action := range tt.apply {
				wantContains(t, "stdout", res.Stdout, "Required user action: "+fp.Replace(action)+"\n")
			}
		})
	}
}
