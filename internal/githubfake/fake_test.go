package githubfake_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	gh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/github"
	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

func status(t *testing.T, fake *githubfake.Server, method, path string) int {
	t.Helper()

	return send(t, fake, method, path, "{}")
}

func send(t *testing.T, fake *githubfake.Server, method, path, body string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, fake.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Authorization", "token gho_test")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}

	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}

	return resp.StatusCode
}

func TestFailureChangingAfterFailsTheChangingRequestAfterThoseLetThrough(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{User: "u", Accounts: []githubfake.Account{
		{Login: "u", ID: 1, Type: "User", Repos: []githubfake.Repo{{Name: "r", ID: 2, Visibility: "private"}}},
	}})
	fake.Fail(githubfake.Failure{Changing: true, After: 1, Times: 1, Status: http.StatusTeapot})

	for _, tt := range []struct {
		method, path string
		want         int
	}{
		// Reads never match.
		{http.MethodGet, "/repos/u/r", http.StatusOK},
		// The first change is let through.
		{http.MethodDelete, "/repos/u/r/actions/variables/A", http.StatusNotFound},
		{http.MethodGet, "/repos/u/r/actions/variables", http.StatusOK},
		// The second fails, whatever its method.
		{http.MethodPost, "/repos/u/r/actions/variables", http.StatusTeapot},
		// Then the failure is spent.
		{http.MethodDelete, "/repos/u/r/actions/variables/A", http.StatusNotFound},
	} {
		if got := status(t, fake, tt.method, tt.path); got != tt.want {
			t.Errorf("%s %s = %d, want %d", tt.method, tt.path, got, tt.want)
		}
	}
}

func TestFailureAfterLetsTheFirstMatchesThrough(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{})
	fake.Fail(githubfake.Failure{Method: http.MethodGet, PathPrefix: "/repos/", After: 1, Times: 1, Status: http.StatusTeapot})

	for i, want := range []bool{false, true, false} {
		if got := status(t, fake, http.MethodGet, "/repos/o/r/installation") == http.StatusTeapot; got != want {
			t.Errorf("request %d failed = %v, want %v", i+1, got, want)
		}
	}
}

func TestFailureOnFailRunsAsTheFailureTakesEffect(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{User: "u", Accounts: []githubfake.Account{
		{Login: "u", ID: 1, Type: "User", Repos: []githubfake.Repo{{Name: "r", ID: 2, Visibility: "private"}}},
	}})

	var calls atomic.Int32

	fake.Fail(githubfake.Failure{
		Changing: true, After: 1, Times: 1, Status: http.StatusTeapot,
		OnFail: func() { calls.Add(1) },
	})

	for range 3 {
		status(t, fake, http.MethodDelete, "/repos/u/r/actions/variables/A")
	}

	if got := calls.Load(); got != 1 {
		t.Errorf("OnFail ran %d times, want 1", got)
	}
}

func TestSeenByHidesAFreeOrganizationsCredentialsFromItsPrivateRepositories(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{Accounts: []githubfake.Account{
		{Login: "free", ID: 1, Type: "Organization", Plan: "free", Repos: []githubfake.Repo{
			{Name: "pvt", ID: 2, Visibility: "private"},
			{Name: "pub", ID: 3, Visibility: "public"},
		}},
	}})
	fake.SetOrgVariable("free", "V", githubfake.OrgItem{Value: "v", Visibility: "all"})

	for repo, want := range map[string]bool{"free/pvt": false, "free/pub": true} {
		if _, vars := fake.SeenBy(repo); (vars["V"] == "v") != want {
			t.Errorf("%s sees V = %v, want %v", repo, !want, want)
		}
	}
}

func TestOrgSecretsAreSealedAndSetWhole(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{User: "u", Accounts: []githubfake.Account{
		{Login: "acme", ID: 1, Type: "Organization", Repos: []githubfake.Repo{{Name: "r", ID: 2, Visibility: "private"}}},
	}})
	fake.SetOrgSecret("acme", "S", githubfake.OrgItem{Value: "old", Visibility: "selected", Repos: []int64{2}})

	client, err := github.NewClient(github.Options{APIURL: fake.URL(), Token: "gho_test"})
	if err != nil {
		t.Fatal(err)
	}

	pk, _, err := client.Actions.GetOrgPublicKey(t.Context(), "acme")
	if err != nil {
		t.Fatal(err)
	}

	sealed, err := github.EncryptSecret(pk, []byte("new"))
	if err != nil {
		t.Fatal(err)
	}

	// GitHub takes a selected secret set without its repositories as
	// visible to none.
	if _, err := client.Actions.CreateOrUpdateOrgSecret(t.Context(), "acme", "S",
		gh.SecretOrgRequest{KeyID: pk.GetKeyID(), EncryptedValue: sealed, Visibility: "selected"}); err != nil {
		t.Fatal(err)
	}

	if sec, _ := fake.OrgSecret("acme", "S"); sec.Value != "new" || len(sec.Repos) != 0 {
		t.Errorf("secret = %+v, want new, visible to none", sec)
	}

	// A value that isn't sealed to the fake's key is refused.
	_, err = client.Actions.CreateOrUpdateOrgSecret(t.Context(), "acme", "S",
		gh.SecretOrgRequest{KeyID: pk.GetKeyID(), EncryptedValue: base64.StdEncoding.EncodeToString([]byte("plain")), Visibility: "all"})
	if github.Status(err) != http.StatusUnprocessableEntity {
		t.Errorf("an unsealed value = %v, want 422", err)
	}
}

// What GitHub did with these on 2026-12-31, tried with a workflow's token.
func TestAnnotationsAreKeptAsGitHubKeepsThem(t *testing.T) {
	t.Parallel()

	fake := githubfaketest.New(t, githubfake.Config{User: "u", Accounts: []githubfake.Account{
		{Login: "u", ID: 1, Type: "User", Repos: []githubfake.Repo{{Name: "r", ID: 2, Visibility: "private"}}},
	}})

	type text struct{ title, message string }

	sent := []text{
		{"empty", ""},
		{"blank", " \n\t\u00a0\u3000"},
		{"short", "  x \n"},
		{strings.Repeat("a", 1024), strings.Repeat("a", 65_535)},
		{strings.Repeat("a", 1025), strings.Repeat("a", 65_536)},
		{strings.Repeat("😀", 257), strings.Repeat("😀", 16_384)},
	}
	want := []text{
		sent[2],
		sent[3],
		sent[3],
		{strings.Repeat("😀", 256), strings.Repeat("😀", 16_383)},
	}

	annotations := make([]githubfake.Annotation, len(sent))
	for i, s := range sent {
		annotations[i] = githubfake.Annotation{
			Path: "a", StartLine: 1, EndLine: 1, AnnotationLevel: "warning", Title: s.title, Message: s.message,
		}
	}

	body, err := json.Marshal(map[string]any{
		"name": "c", "head_sha": strings.Repeat("a", 40),
		"output": githubfake.Output{Title: "t", Summary: "s", Annotations: annotations},
	})
	if err != nil {
		t.Fatal(err)
	}

	without := `{"name": "c", "head_sha": "` + strings.Repeat("a", 40) + `", "output": {"title": "t", "summary": "s", "annotations": [
		{"path": "a", "start_line": 1, "end_line": 1, "annotation_level": "warning"}]}}`
	if got := send(t, fake, http.MethodPost, "/repos/u/r/check-runs", without); got != http.StatusUnprocessableEntity {
		t.Errorf("status without a message = %d, want 422", got)
	}

	if got := send(t, fake, http.MethodPost, "/repos/u/r/check-runs", string(body)); got != http.StatusCreated {
		t.Fatalf("status = %d, want 201", got)
	}

	var got []text
	for _, a := range fake.CheckRuns()[0].Annotations {
		got = append(got, text{a.Title, a.Message})
	}

	if !slices.Equal(got, want) {
		t.Errorf("kept %d annotations, %.200q, want %d, %.200q", len(got), got, len(want), want)
	}
}
