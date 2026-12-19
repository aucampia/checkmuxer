// Package integration_test runs checkmuxer's `github app` commands against
// real GitHub, in the test accounts CONTRIBUTING.md names. They are skipped
// unless CHECKMUXER_TEST_GITHUB=1 is set, as task test:integration does, and
// run one at a time.
package integration_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aucampia/checkmuxer/tests/support/integration"
)

const secretKey = "CHECKMUXER_APP_PRIVATE_KEY" //nolint:gosec // A secret's name.

//nolint:gochecknoglobals // Set once by TestMain.
var it *integration.Run

func TestMain(m *testing.M) {
	run, cleanup, err := integration.Setup()
	if err != nil {
		fmt.Fprintln(os.Stderr, "integration tests:", err)
		os.Exit(1)
	}

	it = run
	code := m.Run()

	cleanup()
	os.Exit(code)
}

func appVars() []string {
	return []string{"CHECKMUXER_APP_ID", "CHECKMUXER_APP_CLIENT_ID", "CHECKMUXER_APP_SLUG", "CHECKMUXER_APP_KEY_FINGERPRINT"}
}

func wantExit(t *testing.T, res integration.Result, code int) {
	t.Helper()

	if res.ExitCode != code {
		t.Fatalf("exit code = %d, want %d\nstdout: %s\nstderr: %s", res.ExitCode, code, res.Stdout, res.Stderr)
	}
}

func wantContains(t *testing.T, what, got string, wants ...string) {
	t.Helper()

	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

// deleteOrgCreds deletes the organization's app credentials, as cleanup.
func deleteOrgCreds(t *testing.T, user string) {
	t.Helper()

	t.Cleanup(func() {
		_, _ = it.TryGH(user, nil, "secret", "delete", secretKey, "--org", it.Org)

		for _, name := range appVars() {
			_, _ = it.TryGH(user, nil, "variable", "delete", name, "--org", it.Org)
		}
	})
}

// deleteRepoCreds deletes a repository's app credentials, as cleanup.
func deleteRepoCreds(t *testing.T, user, repo string) {
	t.Helper()

	t.Cleanup(func() {
		_, _ = it.TryGH(user, nil, "secret", "delete", secretKey, "--repo", repo)

		for _, name := range appVars() {
			_, _ = it.TryGH(user, nil, "variable", "delete", name, "--repo", repo)
		}
	})
}

func repoID(t *testing.T, user, repo string) string {
	t.Helper()

	return strings.TrimSpace(string(it.GH(t, user, nil, "api", "repos/"+repo, "--jq", ".id")))
}

func selected(t *testing.T, user, kind, name string) []int64 {
	t.Helper()

	var got struct {
		Repositories []struct {
			ID int64 `json:"id"`
		} `json:"repositories"`
	}

	if err := json.Unmarshal(it.GH(t, user, nil, "api", "orgs/"+it.Org+"/actions/"+kind+"/"+name+"/repositories"), &got); err != nil {
		t.Fatal(err)
	}

	ids := make([]int64, 0, len(got.Repositories))
	for _, r := range got.Repositories {
		ids = append(ids, r.ID)
	}

	return ids
}

// TestOrganizationCredentialsVisibleToNoRepository sets the organization's
// credentials as key store org does, visible to no repository, makes them
// visible to one as install does, then has uninstall take the repository
// off and delete --remove-credentials delete them.
//
//nolint:paralleltest // One at a time, so gh calls are paced.
func TestOrganizationCredentialsVisibleToNoRepository(t *testing.T) {
	it.Start(t)

	user := it.UserA
	deleteOrgCreds(t, user)

	key := integration.Key(t)
	values := map[string]string{
		"CHECKMUXER_APP_ID": strconv.Itoa(integration.FakeAppID), "CHECKMUXER_APP_CLIENT_ID": integration.FakeAppClientID,
		"CHECKMUXER_APP_SLUG": integration.FakeAppSlug, "CHECKMUXER_APP_KEY_FINGERPRINT": key.Fingerprint,
	}

	it.GH(t, user, key.PEM, "secret", "set", secretKey, "--org", it.Org, "--visibility", "selected", "--no-repos-selected")

	for _, name := range appVars() {
		it.GH(t, user, nil, "api", "--method", "POST", "orgs/"+it.Org+"/actions/variables",
			"-f", "name="+name, "-f", "value="+values[name], "-f", "visibility=selected", "-F", "selected_repository_ids[]", "--silent")
	}

	if ids := selected(t, user, "secrets", secretKey); len(ids) != 0 {
		t.Fatalf("the secret is visible to %v", ids)
	}

	if ids := selected(t, user, "variables", "CHECKMUXER_APP_ID"); len(ids) != 0 {
		t.Fatalf("the variable is visible to %v", ids)
	}

	id := repoID(t, user, it.OrgRepo)
	it.GH(t, user, nil, "api", "--method", "PUT", "orgs/"+it.Org+"/actions/secrets/"+secretKey+"/repositories/"+id, "--silent")

	for _, name := range appVars() {
		it.GH(t, user, nil, "api", "--method", "PUT", "orgs/"+it.Org+"/actions/variables/"+name+"/repositories/"+id, "--silent")
	}

	if ids := selected(t, user, "secrets", secretKey); len(ids) != 1 || strconv.FormatInt(ids[0], 10) != id {
		t.Fatalf("the secret is visible to %v, want %s", ids, id)
	}

	w := it.World(t, user)
	w.WriteRecord(t, integration.AppRecord(it.Org, "organization", "org", ""))

	res := w.App(t, "uninstall", "--repo", it.OrgRepo, "--apply")
	wantExit(t, res, 0)

	if ids := selected(t, user, "secrets", secretKey); len(ids) != 0 {
		t.Errorf("the secret is still visible to %v", ids)
	}

	if ids := selected(t, user, "variables", "CHECKMUXER_APP_KEY_FINGERPRINT"); len(ids) != 0 {
		t.Errorf("the variable is still visible to %v", ids)
	}

	res = w.App(t, "delete", "--owner", it.Org, "--remove-credentials", "--apply")
	wantExit(t, res, 0)

	if _, err := it.TryGH(user, nil, "api", "orgs/"+it.Org+"/actions/secrets/"+secretKey); err == nil {
		t.Error("the organization's secret is still there")
	}

	if _, err := it.TryGH(user, nil, "api", "orgs/"+it.Org+"/actions/variables/CHECKMUXER_APP_ID"); err == nil {
		t.Error("the organization's variables are still there")
	}
}

//nolint:paralleltest // One at a time, so gh calls are paced.
func TestCurrentRepoAndOrg(t *testing.T) {
	it.Start(t)

	w := it.World(t, it.UserA)
	orgClone := w.InDir(integration.Clone(t, it.OrgRepo))
	userClone := w.InDir(integration.Clone(t, it.UserRepo))

	res := orgClone.App(t, "install", "--current-repo")
	wantContains(t, "stdout", res.Stdout, "Using the working directory's repository, "+it.OrgRepo+".")

	res = orgClone.App(t, "uninstall", "--current-org")
	wantContains(t, "stdout", res.Stdout, "Using the working directory's repository, "+it.OrgRepo+".")

	res = userClone.App(t, "install", "--current-org")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, it.UserA+", the owner of "+it.UserRepo+", is a personal account")
}

//nolint:paralleltest // One at a time, so gh calls are paced.
func TestOrgFlagRefusesAUser(t *testing.T) {
	it.Start(t)

	w := it.World(t, it.UserA)

	for _, cmd := range []string{"install", "uninstall"} {
		res := w.App(t, cmd, "--org", it.UserA)
		wantExit(t, res, 1)
		wantContains(t, "stderr", res.Stderr, "--org "+it.UserA+" is a personal account")
	}
}

// TestKeyListFindsAKeySetByAnotherUser has user B set a repository's
// fingerprint variable, and user A, with no record of the key, find it.
//
//nolint:paralleltest // One at a time, so gh calls are paced.
func TestKeyListFindsAKeySetByAnotherUser(t *testing.T) {
	it.Start(t)

	deleteRepoCreds(t, it.UserB, it.OrgRepo)

	key := integration.Key(t)
	it.GH(t, it.UserB, nil, "variable", "set", "CHECKMUXER_APP_KEY_FINGERPRINT", "--repo", it.OrgRepo, "--body", key.Fingerprint)

	w := it.World(t, it.UserA)
	w.WriteRecord(t, integration.AppRecord(it.Org, "organization", "none", ""))

	res := w.App(t, "key", "list", "--owner", it.Org)
	wantExit(t, res, 0)
	wantContains(t, "stdout", res.Stdout, key.Fingerprint+", held by "+it.OrgRepo)
	wantContains(t, "stderr", res.Stderr, "the key "+key.Fingerprint+" is held by "+it.OrgRepo+" but isn't in the App record")
}

// TestRepositorySecretKeptWithoutForce is B15 against a real repository
// secret.
//
//nolint:paralleltest // One at a time, so gh calls are paced.
func TestRepositorySecretKeptWithoutForce(t *testing.T) {
	it.Start(t)

	user := it.UserA
	deleteRepoCreds(t, user, it.UserRepo)

	held := integration.Key(t)
	it.GH(t, user, held.PEM, "secret", "set", secretKey, "--repo", it.UserRepo)
	it.GH(t, user, nil, "variable", "set", "CHECKMUXER_APP_KEY_FINGERPRINT", "--repo", it.UserRepo, "--body", held.Fingerprint)

	w := it.World(t, user)
	w.WriteRecord(t, integration.AppRecord(user, "user", "none", ""))

	keyFile := integration.WriteKey(t, integration.Key(t))

	res := w.App(t, "install", "--repo", it.UserRepo, "--key-file", keyFile, "--apply")
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, held.Fingerprint, "--force")

	got := strings.TrimSpace(string(it.GH(t, user, nil, "variable", "get", "CHECKMUXER_APP_KEY_FINGERPRINT", "--repo", it.UserRepo)))
	if got != held.Fingerprint {
		t.Errorf("the fingerprint variable = %q, want %q", got, held.Fingerprint)
	}

	if _, err := os.Stat(keyFile); err != nil {
		t.Error("deleted the key file it didn't use")
	}
}

//nolint:paralleltest // One at a time, so gh calls are paced.
func TestServerURLNamingAnotherHost(t *testing.T) {
	it.Start(t)

	w := it.World(t, it.UserA).With("GITHUB_SERVER_URL=https://ghe.example.com")

	res := w.App(t, "install", "--repo", it.UserRepo)
	wantExit(t, res, 1)
	wantContains(t, "stderr", res.Stderr, "GITHUB_SERVER_URL is https://ghe.example.com, another host than github.com")
}

const workflowPath = ".github/workflows/checkmuxer-integration.yml"

const workflow = `name: checkmuxer integration
on: workflow_dispatch
permissions: {}
jobs:
  report:
    runs-on: ubuntu-latest
    steps:
      - run: echo "secret=${{ secrets.CHECKMUXER_IT_SECRET != '' }} variable=${{ vars.CHECKMUXER_IT_VARIABLE != '' }}"
`

var reported = regexp.MustCompile(`secret=(true|false) variable=(true|false)`)

// TestOrganizationCredentialsOnGitHubFree is R7: a workflow in the
// organization's repository reports whether it gets the organization's
// secret and variable, selected for it, so a change on GitHub's side shows.
//
//nolint:paralleltest // One at a time, so gh calls are paced.
func TestOrganizationCredentialsOnGitHubFree(t *testing.T) {
	it.Start(t)

	user := it.UserA
	plan := strings.TrimSpace(string(it.GH(t, user, nil, "api", "orgs/"+it.Org, "--jq", ".plan.name")))
	visibility := strings.TrimSpace(string(it.GH(t, user, nil, "api", "repos/"+it.OrgRepo, "--jq", ".visibility")))
	want := plan != "free" || visibility == "public"

	t.Cleanup(func() {
		_, _ = it.TryGH(user, nil, "secret", "delete", "CHECKMUXER_IT_SECRET", "--org", it.Org)
		_, _ = it.TryGH(user, nil, "variable", "delete", "CHECKMUXER_IT_VARIABLE", "--org", it.Org)
	})

	it.GH(t, user, []byte("set"), "secret", "set", "CHECKMUXER_IT_SECRET", "--org", it.Org, "--visibility", "selected", "--repos", it.OrgRepo)
	it.GH(t, user, nil, "variable", "set", "CHECKMUXER_IT_VARIABLE", "--org", it.Org, "--visibility", "selected", "--repos", it.OrgRepo, "--body", "set")

	it.GH(t, user, nil, "api", "--method", "PUT", "repos/"+it.OrgRepo+"/contents/"+workflowPath,
		"-f", "message=test: add the checkmuxer integration workflow",
		"-f", "content="+base64.StdEncoding.EncodeToString([]byte(workflow)), "--silent")
	t.Cleanup(func() {
		sha, err := it.TryGH(user, nil, "api", "repos/"+it.OrgRepo+"/contents/"+workflowPath, "--jq", ".sha")
		if err != nil {
			return
		}

		_, _ = it.TryGH(user, nil, "api", "--method", "DELETE", "repos/"+it.OrgRepo+"/contents/"+workflowPath,
			"-f", "message=test: remove the checkmuxer integration workflow", "-f", "sha="+strings.TrimSpace(string(sha)), "--silent")
	})

	started := time.Now().UTC().Add(-time.Minute)

	var err error

	for range 10 {
		if _, err = it.TryGH(user, nil, "workflow", "run", "checkmuxer-integration.yml", "--repo", it.OrgRepo); err == nil {
			break
		}
	}

	if err != nil {
		t.Fatalf("dispatching the workflow: %v", err)
	}

	runID := waitForRun(t, user, started)
	t.Cleanup(func() {
		_, _ = it.TryGH(user, nil, "api", "--method", "DELETE", "repos/"+it.OrgRepo+"/actions/runs/"+runID, "--silent")
	})

	m := reported.FindStringSubmatch(string(it.GH(t, user, nil, "run", "view", runID, "--repo", it.OrgRepo, "--log")))
	if m == nil {
		t.Fatal("the run's log doesn't say what it got")
	}

	if got := m[1] == "true" && m[2] == "true"; got != want {
		t.Errorf("on plan %s, a %s repository got the organization's secret: %s, variable: %s; want both %t", plan, visibility, m[1], m[2], want)
	}
}

// waitForRun waits for the dispatched run to complete, and returns its id.
func waitForRun(t *testing.T, user string, since time.Time) string {
	t.Helper()

	for range 90 {
		var runs []struct {
			ID         int64     `json:"databaseId"` //nolint:tagliatelle // gh's field.
			Status     string    `json:"status"`
			Conclusion string    `json:"conclusion"`
			CreatedAt  time.Time `json:"createdAt"` //nolint:tagliatelle // gh's field.
		}

		out := it.GH(t, user, nil, "run", "list", "--workflow", "checkmuxer-integration.yml", "--repo", it.OrgRepo,
			"--event", "workflow_dispatch", "--limit", "1", "--json", "databaseId,status,conclusion,createdAt")
		if err := json.Unmarshal(out, &runs); err != nil {
			t.Fatal(err)
		}

		if len(runs) == 1 && runs[0].CreatedAt.After(since) && runs[0].Status == "completed" {
			if runs[0].Conclusion != "success" {
				t.Fatalf("the run %d ended %s", runs[0].ID, runs[0].Conclusion)
			}

			return strconv.FormatInt(runs[0].ID, 10)
		}
	}

	t.Fatal("the run didn't complete in time")

	return ""
}
