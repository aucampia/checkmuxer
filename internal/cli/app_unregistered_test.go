package cli_test

import (
	"net/http"
	"syscall"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// An interrupt during a call that create or setup makes before registering,
// such as the one after a keyring check it waited out.
func TestAppSaysNothingWasRegisteredWhenInterruptedBeforehand(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		path string
		// after lets that many requests for path through first.
		after int
		args  []string
	}{
		"setup, checking the repository": {"/repos/" + spec.UserRepo, 0, []string{"setup", "--repo", spec.UserRepo}},
		"create, checking the owner":     {"/users/" + spec.AppOrg, 0, []string{"create", "--owner", spec.AppOrg}},
		"create, reading the plan":       {"/orgs/" + spec.AppOrg, 0, []string{"create", "--owner", spec.AppOrg}},
		"setup, reading the plan again": {"/orgs/" + spec.AppOrg, 1, []string{
			"setup", "--owner", spec.AppOrg, "--repo", spec.OrgRepo, "--key-store", "org",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			reached, answer := make(chan struct{}), make(chan struct{})
			// Before the fake closes, which waits for its requests.
			t.Cleanup(func() { close(answer) })
			w.Fake.Fail(githubfake.Failure{
				Method: http.MethodGet, Path: tt.path, After: tt.after, Times: 1, Status: http.StatusNotFound,
				OnFail: func() {
					close(reached)
					<-answer
				},
			})

			proc := w.StartApp(t, append(tt.args, "--apply", "--no-browser")...)

			select {
			case <-reached:
			case <-time.After(spec.DefaultTimeout):
				t.Fatalf("never asked for %s", tt.path)
			}

			if err := proc.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}

			res := proc.Wait()
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "nothing was registered: ", "context canceled")
			wantLacks(t, "stderr", res.Stderr, "GitHub Free")
		})
	}
}

// interruptAt runs args, interrupting it during its GET of path.
func interruptAt(t *testing.T, w *spec.AppWorld, path string, args ...string) spec.Result {
	t.Helper()

	reached, answer := make(chan struct{}), make(chan struct{})
	// Before the fake closes, which waits for its requests.
	t.Cleanup(func() { close(answer) })
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, Path: path, Times: 1, Status: http.StatusNotFound,
		OnFail: func() {
			close(reached)
			<-answer
		},
	})

	proc := w.StartApp(t, args...)

	select {
	case <-reached:
	case <-time.After(spec.DefaultTimeout):
		t.Fatalf("never asked for %s", path)
	}

	if err := proc.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}

	return proc.Wait()
}

func TestAppInstallSaysNothingWasSetWhenInterruptedBeforeInstalling(t *testing.T) {
	t.Parallel()

	org := []string{"install", "--org", spec.AppOrg, "--no-browser", "--apply"}
	repo := installRepo(spec.OrgRepo, "--apply")
	plan := "/orgs/" + spec.AppOrg

	for name, tt := range map[string]struct {
		// keyless says no key is at hand to check the installation with.
		keyless bool
		path    string
		target  string
		args    []string
	}{
		"the plan, for a repository":       {path: plan, target: spec.OrgRepo, args: repo},
		"the plan, for an organization":    {path: plan, target: spec.AppOrg, args: org},
		"the check, for a repository":      {path: "/repos/" + spec.OrgRepo + "/installation", target: spec.OrgRepo, args: repo},
		"the listing, for a repository":    {keyless: true, path: plan + "/installations", target: spec.OrgRepo, args: repo},
		"the listing, for an organization": {keyless: true, path: plan + "/installations", target: spec.AppOrg, args: org},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var w *spec.AppWorld
			if tt.keyless {
				w = spec.NewAppWorld(t, spec.WorldOptions{})
				w.OrgAppOrgStore(t)
			} else {
				w, _ = orgFileApp(t)
			}

			res := interruptAt(t, w, tt.path, tt.args...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "context canceled; nothing was set on "+tt.target)
			wantLacks(t, "stderr", res.Stderr, "GitHub Free", "can't check")
			wantNoAppChanges(t, w)
		})
	}
}

func TestAppSaysNothingOfRegistrationWhenInterruptedFinishingAnOrgApp(t *testing.T) {
	t.Parallel()

	w, _, _ := unfinishedOrgApp(t)

	res := interruptAt(t, w, "/orgs/"+spec.AppOrg, "create", "--owner", spec.AppOrg, "--apply", "--no-browser")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "context canceled")
	wantLacks(t, "stderr", res.Stderr, "nothing was registered")
}
