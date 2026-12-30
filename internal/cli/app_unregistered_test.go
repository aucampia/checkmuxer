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
