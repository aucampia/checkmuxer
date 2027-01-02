package cli

import (
	"fmt"
	"slices"
)

// environment is every environment variable checkmuxer reads. The
// Environment sections of docs/cli.md and docs/reporting.md list the same
// ones, which a spec test checks.
var environment = []string{
	"BROWSER",
	"CHECKMUXER_APP_CLIENT_ID",
	"CHECKMUXER_APP_HOSTNAME",
	"CHECKMUXER_APP_ID",
	"CHECKMUXER_APP_KEY_SOURCE",
	"CHECKMUXER_APP_KEY_STORE",
	"CHECKMUXER_APP_NAME",
	"CHECKMUXER_APP_NO_BROWSER",
	"CHECKMUXER_APP_ORG",
	"CHECKMUXER_APP_OWNER",
	"CHECKMUXER_APP_PRIVATE_KEY",
	"CHECKMUXER_APP_REPO",
	"CHECKMUXER_APP_VERBOSE",
	"CHECKMUXER_CODE_SCANNING",
	"CHECKMUXER_COLOR",
	"CHECKMUXER_DATA_DIR",
	"CHECKMUXER_DOWNLOAD_DIR",
	"CHECKMUXER_DRY_RUN",
	"CHECKMUXER_FAKE_ADDR",
	"CHECKMUXER_FAKE_HEAD_SHA",
	"CHECKMUXER_FAKE_NO_FINALIZE",
	"CHECKMUXER_FAKE_NO_REPORT",
	"CHECKMUXER_FAKE_QUIET",
	"CHECKMUXER_FAKE_REPO",
	"CHECKMUXER_FAKE_REPORT",
	"CHECKMUXER_FAKE_REPORT_FORMAT",
	"CHECKMUXER_FINDINGS_FILE",
	"CHECKMUXER_FINDINGS_FORMAT",
	"CHECKMUXER_HEAD_SHA",
	"CHECKMUXER_JOB_LOG",
	"CHECKMUXER_NAME",
	"CHECKMUXER_NAMESPACE",
	"CHECKMUXER_NAMESPACE_SEPARATOR",
	"CHECKMUXER_REPORT",
	"CHECKMUXER_SCOPE",
	"CHECKMUXER_STATE_DIR",
	"CHECKMUXER_TOKEN",
	"CHECKMUXER_VERBOSE",
	"FORCE_COLOR",
	"GH_HOST",
	"GH_REPO",
	"GITHUB_ACTIONS",
	"GITHUB_API_URL",
	"GITHUB_JOB",
	"GITHUB_REF",
	"GITHUB_REPOSITORY",
	"GITHUB_RUN_ATTEMPT",
	"GITHUB_RUN_ID",
	"GITHUB_SERVER_URL",
	"GITHUB_STEP_SUMMARY",
	"GITHUB_TOKEN",
	"GITHUB_WORKSPACE",
	"GOCACHE",
	"HOME",
	"NO_COLOR",
	"PATH",
	"RUNNER_TEMP",
	"XDG_DATA_HOME",
	"XDG_DOWNLOAD_DIR",
}

// Environment returns the names of the environment variables checkmuxer
// reads, sorted.
func Environment() []string {
	return slices.Sorted(slices.Values(environment))
}

// DeclaredLookup wraps lookup so that reading a variable missing from
// Environment panics, which any test that reaches the read then shows, so
// the list, and the docs checked against it, can't fall behind the code.
func DeclaredLookup(lookup func(string) (string, bool)) func(string) (string, bool) {
	return func(name string) (string, bool) {
		if !slices.Contains(environment, name) {
			panic(fmt.Sprintf("checkmuxer reads the environment variable %s, which isn't in cli.Environment", name))
		}

		return lookup(name)
	}
}
