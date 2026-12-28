package cli_test

import (
	"net/http"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

func TestAppFindStopsOnWhatItCannotUse(t *testing.T) {
	t.Parallel()

	orgVars := func(vars map[string]string) func(*spec.AppWorld) {
		return func(w *spec.AppWorld) {
			for name, v := range vars {
				w.Fake.SetOrgVariable(spec.AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "all"})
			}
		}
	}
	repoVars := func(vars map[string]string) func(*spec.AppWorld) {
		return func(w *spec.AppWorld) {
			for name, v := range vars {
				w.Fake.SetRepoVariable(spec.OrgRepo, name, v)
			}
		}
	}
	fail := func(path string) func(*spec.AppWorld) {
		return func(w *spec.AppWorld) {
			w.Fake.Fail(githubfake.Failure{Method: http.MethodGet, Path: path, Times: 100, Status: http.StatusInternalServerError, Body: "broken " + path})
		}
	}

	for _, tt := range []struct {
		name  string
		repo  string
		setup func(*spec.AppWorld)
		args  []string
		wants []string
	}{
		{"no app of a user", spec.UserRepo, nil, nil, []string{"found no app of " + spec.AppUser, "github app create --hostname"}},
		{
			"a zero id", spec.OrgRepo, orgVars(map[string]string{spec.VarID: "0"}), nil,
			[]string{spec.VarID + ` is "0", not an app id`},
		},
		{
			"a repository's id that isn't one", spec.OrgRepo, repoVars(map[string]string{spec.VarID: "x"}), nil,
			[]string{spec.OrgRepo + "'s variables", `is "x", not an app id`},
		},
		{
			"places with different ids and slugs", spec.OrgRepo,
			func(w *spec.AppWorld) {
				orgVars(map[string]string{spec.VarID: "22", spec.VarSlug: "one"})(w)
				repoVars(map[string]string{spec.VarID: "23", spec.VarSlug: "two"})(w)
			}, nil,
			[]string{"disagree", "id 22, slug one", "id 23, slug two"},
		},
		{
			"places with different slugs alone", spec.OrgRepo,
			func(w *spec.AppWorld) {
				orgVars(map[string]string{spec.VarSlug: "one", spec.VarClientID: "Iv1"})(w)
				repoVars(map[string]string{spec.VarSlug: "two"})(w)
			}, nil,
			[]string{"disagree", "slug one, client id Iv1", "slug two"},
		},
		{
			"a slug alone, and no key", spec.OrgRepo, orgVars(map[string]string{spec.VarSlug: spec.OrgAppSlug}), nil,
			[]string{"but not its id or client id", "give --key-file or --key-source new"},
		},
		{
			"the organization's variables unreadable", spec.OrgRepo, fail("/orgs/" + spec.AppOrg + "/actions/variables"), nil,
			[]string{"broken /orgs/"},
		},
		{
			"the repository's variables unreadable", spec.OrgRepo, fail("/repos/" + spec.OrgRepo + "/actions/variables"), nil,
			[]string{"broken /repos/"},
		},
		{
			"the organization's installations unreadable", spec.OrgRepo, fail("/orgs/" + spec.AppOrg + "/installations"), nil,
			[]string{"broken /orgs/" + spec.AppOrg + "/installations"},
		},
		{
			"another tool's app installed alone", spec.OrgRepo,
			func(w *spec.AppWorld) { w.Fake.Install(99, spec.AppOrg, "all") }, nil,
			[]string{"found no app of " + spec.AppOrg, "create --owner " + spec.AppOrg},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{ExtraApps: []githubfake.App{
				{ID: 99, Slug: "other-tool", ClientID: "Iv99", Owner: spec.AppOrg, OwnerType: "Organization"},
			}})
			if tt.setup != nil {
				tt.setup(w)
			}

			res := w.App(t, append([]string{"install", "--repo", tt.repo, "--apply", "--no-browser"}, tt.args...)...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, tt.wants...)
			wantNoAppChanges(t, w)

			if apps := w.Record(t); len(apps) != 0 {
				t.Errorf("record = %+v", apps)
			}
		})
	}
}

func TestAppFindCompletesAnIDAloneWithTheKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarID, githubfake.OrgItem{Value: "22", Visibility: "all"})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-file", w.WriteKey(t, "org.pem", w.Keys[1]), "--apply", "--no-browser")
	wantExit(t, res, 0)

	apps := w.Record(t)
	if len(apps) != 1 || apps[0].Slug != spec.OrgAppSlug || apps[0].ClientID != spec.OrgAppClientID {
		t.Errorf("record = %+v", apps)
	}
}

func TestAppFindDryRunOfANewKeyShowsWhatIsNotKnownYet(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarSlug, githubfake.OrgItem{Value: spec.OrgAppSlug, Visibility: "all"})

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "new", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "<app-id>", "<client-id>")
	wantNoAppChanges(t, w)
}

func TestAppFindDryRunOfANewKeyShowsAnUnknownSlug(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarID, githubfake.OrgItem{Value: "22", Visibility: "all"})

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-source", "new", "--no-browser")
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, "<client-id>", "<slug>")
	wantNoAppChanges(t, w)
}

func TestAppFindCompletesAClientIDWithTheKey(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarID, githubfake.OrgItem{Value: "22", Visibility: "all"})
	w.Fake.SetOrgVariable(spec.AppOrg, spec.VarSlug, githubfake.OrgItem{Value: spec.OrgAppSlug, Visibility: "all"})
	w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

	res := w.App(t, "install", "--repo", spec.OrgRepo, "--key-file", w.WriteKey(t, "org.pem", w.Keys[1]), "--apply", "--no-browser")
	wantExit(t, res, 0)

	if apps := w.Record(t); len(apps) != 1 || apps[0].ClientID != spec.OrgAppClientID {
		t.Errorf("record = %+v", apps)
	}
}
