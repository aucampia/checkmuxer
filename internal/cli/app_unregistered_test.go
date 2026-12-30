package cli_test

import (
	"net/http"
	"strings"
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

	return interruptAfter(t, w, http.MethodGet, path, func(*spec.Process) {}, args...)
}

// interruptAfter is interruptAt for a call with method, doing what act does
// once args run.
func interruptAfter(t *testing.T, w *spec.AppWorld, method, path string, act func(*spec.Process), args ...string) spec.Result {
	t.Helper()

	reached, answer := make(chan struct{}), make(chan struct{})
	// Before the fake closes, which waits for its requests.
	t.Cleanup(func() { close(answer) })
	w.Fake.Fail(githubfake.Failure{
		Method: method, Path: path, Times: 1, Status: http.StatusNotFound,
		OnFail: func() {
			close(reached)
			<-answer
		},
	})

	proc := w.StartApp(t, args...)
	act(proc)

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
		"the plan, for a repository":          {path: plan, target: spec.OrgRepo, args: repo},
		"the plan, for an organization":       {path: plan, target: spec.AppOrg, args: org},
		"the check, for a repository":         {path: "/repos/" + spec.OrgRepo + "/installation", target: spec.OrgRepo, args: repo},
		"the listing, for a repository":       {keyless: true, path: plan + "/installations", target: spec.OrgRepo, args: repo},
		"the listing, for an organization":    {keyless: true, path: plan + "/installations", target: spec.AppOrg, args: org},
		"the repository itself":               {path: "/repos/" + spec.OrgRepo, target: spec.OrgRepo, args: repo},
		"the variables, for an organization":  {path: plan + "/actions/variables", target: spec.AppOrg, args: org},
		"the stored key, for a repository":    {path: "/app", target: spec.OrgRepo, args: repo},
		"the stored key, for an organization": {path: "/app", target: spec.AppOrg, args: org},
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
			wantLacks(t, "stderr", res.Stderr, "GitHub Free", "can't check the installation", "can't use the stored key")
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

func TestAppInstallSaysNothingWasSetWhenInterruptedCheckingANewKey(t *testing.T) {
	t.Parallel()

	for target, args := range map[string][]string{
		spec.OrgRepo: installRepo(spec.OrgRepo),
		spec.AppOrg:  {"install", "--org", spec.AppOrg, "--no-browser"},
	} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()

			w := spec.NewAppWorld(t, spec.WorldOptions{})
			storeApp(t, w, spec.AppOrg, "none", "")
			w.Fake.Install(spec.OrgAppID, spec.AppOrg, "all")

			res := interruptAfter(t, w, http.MethodGet, "/app", func(proc *spec.Process) {
				proc.WaitForStdout(t, waitingForKey)
				downloadKey(t, w, spec.OrgAppSlug, w.Keys[1])
			}, append(args, "--key-source", "new", "--apply")...)
			wantExit(t, res, 1)
			wantContains(t, "stderr", res.Stderr, "; nothing was set on "+target)
			wantSaidOnce(t, res.Stderr)
			wantNoAppChanges(t, w)
		})
	}
}

func wantSaidOnce(t *testing.T, stderr string) {
	t.Helper()

	if n := strings.Count(stderr, "nothing was set"); n != 1 {
		t.Errorf("said %d times that nothing was set:\n%s", n, stderr)
	}
}

func TestAppInstallOrgDoesNotSayNothingWasSetOnceItSetsTheSecret(t *testing.T) {
	t.Parallel()

	w, _ := orgFileApp(t)

	res := interruptAfter(t, w, http.MethodPost, "/orgs/"+spec.AppOrg+"/actions/variables", func(*spec.Process) {},
		"install", "--org", spec.AppOrg, "--no-browser", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "context canceled")
	wantLacks(t, "stderr", res.Stderr, "nothing was set")
}

// uninstall goes on without the key, so it says why.
func TestAppUninstallSaysWhyItLeftTheKeyWhenInterrupted(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)

	res := interruptAt(t, w, "/app", "uninstall", "--repo", spec.UserRepo, "--no-browser", "--apply")
	wantContains(t, "stderr", res.Stderr, "can't use the stored key")
}

func TestAppInstallAsksForNoInstallOnceInterruptedCheckingForOne(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	storeApp(t, w, spec.AppOrg, "none", "")

	res := interruptAfter(t, w, http.MethodGet, "/repos/"+spec.OrgRepo+"/installation", func(proc *spec.Process) {
		proc.WaitForStdout(t, waitingForKey)
		downloadKey(t, w, spec.OrgAppSlug, w.Keys[1])
	}, installRepo(spec.OrgRepo, "--key-source", "new", "--apply")...)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "; nothing was set on "+spec.OrgRepo)
	wantSaidOnce(t, res.Stderr)
	wantLacks(t, "stdout", res.Stdout, "install page")
	wantLacks(t, "stderr", res.Stderr, "install page")
}
