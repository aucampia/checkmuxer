package spec_test

import (
	"net/http"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	spec "github.com/aucampia/checkmuxer/tests/support/spec"
)

// The output names the key a secret may hold, when the variable naming it is
// gone and setting the secret failed.
func TestGitHubAppInstallNamesTheKeyWhenItsVariableIsGone(t *testing.T) {
	t.Parallel()

	w := spec.NewAppWorld(t, spec.WorldOptions{})
	w.UserAppFileStore(t)
	w.Fake.Install(spec.UserAppID, spec.AppUser, "all")
	w.SetRepoCreds(t, spec.UserRepo, spec.UserAppID, spec.UserAppSlug, spec.UserAppClientID, w.Keys[1])
	w.Fake.Fail(githubfake.Failure{Method: http.MethodPut, Path: "/repos/octo-user/tools/actions/secrets/" + spec.SecretKey,
		Times: 1, Status: http.StatusInternalServerError})

	res := w.App(t, "install", "--repo", spec.UserRepo, "--key-source", "record", "--force", "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, spec.Fingerprint(t, w.Keys[1]))
}
