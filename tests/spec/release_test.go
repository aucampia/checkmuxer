package spec_test

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/tests/support/spec"
)

// releaseVersion is the version of the newest release, or on a release pull
// request of the one it makes.
func releaseVersion(t *testing.T) string {
	t.Helper()

	var manifest map[string]string
	if err := json.Unmarshal([]byte(spec.RepoFile(t, ".release-please-manifest.json")), &manifest); err != nil {
		t.Fatal(err)
	}

	return manifest["."]
}

func TestActionInstallsItsOwnReleaseByDefault(t *testing.T) {
	t.Parallel()

	input := regexp.MustCompile(`(?m)^  version:\n(?:    .*\n)*?    default: "([^"]*)" # x-release-please-version$`)

	got := input.FindStringSubmatch(spec.RepoFile(t, "action.yml"))
	if want := releaseVersion(t); got == nil || got[1] != want {
		t.Errorf("action.yml's default version is %q, want %q", got, want)
	}

	if config := spec.RepoFile(t, "release-please-config.json"); !strings.Contains(config, `"path": "action.yml"`) {
		t.Error("release-please-config.json doesn't have release-please update action.yml")
	}
}

func TestReleaseNotesShowHowToInstallTheRelease(t *testing.T) {
	t.Parallel()

	const sha = "0123456789abcdef0123456789abcdef01234567"

	version := releaseVersion(t)
	notes := spec.ReleaseNotes(t, "v"+version, sha, "The release's own notes.\n")

	if want := "\n- uses: aucampia/checkmuxer@" + sha + " # v" + version + "\n"; !strings.Contains(notes, want) {
		t.Errorf("notes lack %q:\n%s", want, notes)
	}

	for _, placeholder := range []string{"X.Y.Z", "COMMIT_SHA"} {
		if strings.Contains(notes, placeholder) {
			t.Errorf("notes still hold %s:\n%s", placeholder, notes)
		}
	}

	if !strings.HasSuffix(notes, "\nThe release's own notes.\n") {
		t.Errorf("notes don't end with the release's own:\n%s", notes)
	}
}
