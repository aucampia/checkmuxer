package spec_test

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

var installMsg = regexp.MustCompile(`Required user action: install the app \S+ there, on`)

func wantExit(t *testing.T, res spec.Result, code int) {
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

func wantLacks(t *testing.T, what, got string, nots ...string) {
	t.Helper()

	for _, n := range nots {
		if strings.Contains(got, n) {
			t.Errorf("%s has %q:\n%s", what, n, got)
		}
	}
}

func wantRepoCreds(t *testing.T, w *spec.AppWorld, repo string, id int64, slug, clientID string, key spec.App) {
	t.Helper()

	want := spec.AppVarValues(t, id, slug, clientID, key)

	if got := w.Fake.RepoVariables(repo); !maps.Equal(got, want) {
		t.Errorf("%s's variables = %v, want %v", repo, got, want)
	}

	if got, _ := w.Fake.RepoSecret(repo, spec.SecretKey); got != key.KeyPEM {
		t.Errorf("%s's secret isn't the key", repo)
	}
}

func wantNoRepoCreds(t *testing.T, w *spec.AppWorld, repo string) {
	t.Helper()

	if got := w.Fake.RepoVariables(repo); len(got) != 0 {
		t.Errorf("%s's variables = %v, want none", repo, got)
	}

	if _, ok := w.Fake.RepoSecret(repo, spec.SecretKey); ok {
		t.Errorf("%s still has the secret", repo)
	}
}

func wantNoChanges(t *testing.T, w *spec.AppWorld) {
	t.Helper()

	for _, r := range w.Changes() {
		t.Errorf("changed something: %s %s", r.Method, r.Path)
	}
}

// wantOpened checks that the browser was opened on exactly the pages wants
// names, in any order, since each page is opened in the background.
func wantOpened(t *testing.T, w *spec.AppWorld, wants ...string) {
	t.Helper()

	got := slices.Sorted(slices.Values(w.Opened(t)))
	if want := slices.Sorted(slices.Values(wants)); !slices.Equal(got, want) {
		t.Errorf("opened %v, want %v in any order", got, want)
	}
}

func regexpQuote(s string) *regexp.Regexp { return regexp.MustCompile(regexp.QuoteMeta(s)) }

func orgItem(visibility string) githubfake.OrgItem {
	return githubfake.OrgItem{Value: "x", Visibility: visibility}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// readFile is the file's content, failing the test when it can't be read.
func readFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// removeAtCleanup deletes path once the test is done.
func removeAtCleanup(t *testing.T, path string) {
	t.Helper()

	t.Cleanup(func() {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
	})
}
