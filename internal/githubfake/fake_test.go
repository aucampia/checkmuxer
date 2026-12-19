package githubfake_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

func status(t *testing.T, fake *githubfake.Server, method, path string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, fake.URL()+path, strings.NewReader("{}"))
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
