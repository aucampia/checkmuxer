// Package config reads checkmuxer's settings from the environment into one
// struct, as docs/reporting.md lists them.
package config

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/values"
)

const (
	defaultAPIURL    = "https://api.github.com"
	defaultServerURL = "https://github.com"
	localStateDir    = ".cache/checkmuxer"
	localJobDir      = "local"
)

// CredentialKind says which credential reporting uses.
type CredentialKind int

// The credentials, in the order Credential prefers them after none.
const (
	CredentialNone CredentialKind = iota
	CredentialCheckmuxerToken
	CredentialApp
	CredentialGitHubToken
)

func (k CredentialKind) String() string {
	switch k {
	case CredentialCheckmuxerToken:
		return "CHECKMUXER_TOKEN"
	case CredentialApp:
		return "GitHub App"
	case CredentialGitHubToken:
		return "GITHUB_TOKEN"
	case CredentialNone:
		return "none"
	default:
		return "none"
	}
}

// Config holds everything checkmuxer reads from the environment.
type Config struct {
	Actions bool

	CheckmuxerToken  string
	AppClientID      string
	AppPrivateKey    string
	GitHubToken      string
	Repository       string
	APIURL           string
	ServerURL        string
	RunID            string
	RunAttempt       string
	Job              string
	Ref              string
	HeadSHA          string
	RunnerTemp       string
	StepSummary      string
	Workspace        string
	StateDirOverride string
	Scope            string
	DryRun           bool
	// ReportOff says the job turned reporting off itself. It comes from an
	// option of the reporting commands, which Load leaves to them.
	ReportOff bool
	// badRepository and badHeadSHA say the setting is there, but can't be
	// used, so it is left empty.
	badRepository bool
	badHeadSHA    bool
	// Namespace and Separator come from the options of the reporting
	// commands, which Load leaves to them.
	Namespace string
	Separator string
}

// Load reads the config through lookup, which is os.LookupEnv outside tests.
// It never fails: a value it can't use is left out, and a warning says why,
// since a bad setting must not fail the job.
func Load(lookup func(string) (string, bool)) (Config, []string) {
	get := func(name string) string {
		v, _ := lookup(name)
		return strings.TrimSpace(v)
	}

	var warnings []string

	cfg := Config{
		Actions:          get("GITHUB_ACTIONS") == "true",
		CheckmuxerToken:  get("CHECKMUXER_TOKEN"),
		AppClientID:      get("CHECKMUXER_APP_CLIENT_ID"),
		AppPrivateKey:    get("CHECKMUXER_APP_PRIVATE_KEY"),
		GitHubToken:      get("GITHUB_TOKEN"),
		Repository:       get("GITHUB_REPOSITORY"),
		APIURL:           strings.TrimRight(orDefault(get("GITHUB_API_URL"), defaultAPIURL), "/"),
		ServerURL:        strings.TrimRight(orDefault(get("GITHUB_SERVER_URL"), defaultServerURL), "/"),
		RunID:            get("GITHUB_RUN_ID"),
		RunAttempt:       get("GITHUB_RUN_ATTEMPT"),
		Job:              get("GITHUB_JOB"),
		Ref:              get("GITHUB_REF"),
		RunnerTemp:       get("RUNNER_TEMP"),
		StepSummary:      get("GITHUB_STEP_SUMMARY"),
		Workspace:        get("GITHUB_WORKSPACE"),
		StateDirOverride: get("CHECKMUXER_STATE_DIR"),
		Scope:            get("CHECKMUXER_SCOPE"),
	}

	if cfg.Repository != "" && !validRepository(cfg.Repository) {
		warnings = append(warnings, fmt.Sprintf("GITHUB_REPOSITORY %q isn't OWNER/NAME; reporting is off", cfg.Repository))
		cfg.Repository, cfg.badRepository = "", true
	}

	if (cfg.AppClientID == "") != (cfg.AppPrivateKey == "") {
		warnings = append(warnings, "only one of CHECKMUXER_APP_CLIENT_ID and CHECKMUXER_APP_PRIVATE_KEY is set; the GitHub App isn't used")
		cfg.AppClientID, cfg.AppPrivateKey = "", ""
	}

	if sha := get("CHECKMUXER_HEAD_SHA"); sha != "" {
		if err := new(values.SHA1).UnmarshalText([]byte(sha)); err != nil {
			warnings = append(warnings, fmt.Sprintf("CHECKMUXER_HEAD_SHA %v; reporting is off", err))
			cfg.badHeadSHA = true
		} else {
			cfg.HeadSHA = sha
		}
	}

	dryRun, ok := ParseBool(get("CHECKMUXER_DRY_RUN"))
	if !ok {
		// An unreadable value errs towards making no API calls.
		warnings = append(warnings, fmt.Sprintf("CHECKMUXER_DRY_RUN %q isn't a boolean; taking it as true", get("CHECKMUXER_DRY_RUN")))
		dryRun = true
	}

	cfg.DryRun = dryRun

	return cfg, warnings
}

// Credential is the credential reporting uses: CHECKMUXER_TOKEN, then the
// GitHub App, then GITHUB_TOKEN.
func (c Config) Credential() CredentialKind {
	switch {
	case c.CheckmuxerToken != "":
		return CredentialCheckmuxerToken
	case c.AppClientID != "" && c.AppPrivateKey != "":
		return CredentialApp
	case c.GitHubToken != "":
		return CredentialGitHubToken
	default:
		return CredentialNone
	}
}

// ReportingExpected says whether checkmuxer is meant to report here: in a
// GitHub Actions job that hasn't turned it off.
func (c Config) ReportingExpected() bool { return c.Actions && !c.ReportOff }

// NotReporting gives the reasons checkmuxer doesn't report, none when it does.
// Where it isn't expected to, that is the only one given.
func (c Config) NotReporting() []string {
	switch {
	case !c.Actions:
		return []string{"not in GitHub Actions"}
	case c.ReportOff:
		return []string{"reporting is turned off"}
	}

	var reasons []string

	switch {
	case c.badRepository:
		reasons = append(reasons, "GITHUB_REPOSITORY isn't OWNER/NAME")
	case c.Repository == "":
		reasons = append(reasons, "GITHUB_REPOSITORY isn't set")
	}

	switch {
	case c.badHeadSHA:
		reasons = append(reasons, "CHECKMUXER_HEAD_SHA isn't a SHA-1")
	case c.HeadSHA == "":
		reasons = append(reasons, "CHECKMUXER_HEAD_SHA isn't set")
	}

	if !c.DryRun && c.Credential() == CredentialNone {
		reasons = append(reasons, "no token is set")
	}

	return reasons
}

// ReportingEnabled says whether checkmuxer reports at all. Without it every
// command passes through and keeps no state.
func (c Config) ReportingEnabled() bool { return len(c.NotReporting()) == 0 }

// Owner is GITHUB_REPOSITORY's owner.
func (c Config) Owner() string {
	owner, _, _ := strings.Cut(c.Repository, "/")
	return owner
}

// Name is GITHUB_REPOSITORY's repository name.
func (c Config) Name() string {
	_, name, _ := strings.Cut(c.Repository, "/")
	return name
}

// SARIFRef is the ref code scanning takes with the head sha: on a pull
// request GITHUB_REF is the merge ref, which code scanning rejects with the
// head sha, so it becomes the head ref, as github/codeql-action does.
func (c Config) SARIFRef() string {
	if strings.HasPrefix(c.Ref, "refs/pull/") && strings.HasSuffix(c.Ref, "/merge") {
		return strings.TrimSuffix(c.Ref, "/merge") + "/head"
	}

	return c.Ref
}

// DetailsURL links a check run to the workflow run, or is empty.
func (c Config) DetailsURL() string {
	if c.Repository == "" || c.RunID == "" {
		return ""
	}

	u := c.ServerURL + "/" + c.Repository + "/actions/runs/" + c.RunID
	if c.RunAttempt != "" {
		u += "/attempts/" + c.RunAttempt
	}

	return u
}

// StateDir is the state directory: CHECKMUXER_STATE_DIR, else RUNNER_TEMP's
// under Actions, else .cache/checkmuxer.
func (c Config) StateDir() string {
	switch {
	case c.StateDirOverride != "":
		return c.StateDirOverride
	case c.Actions && c.RunnerTemp != "":
		return filepath.Join(c.RunnerTemp, "checkmuxer")
	default:
		return localStateDir
	}
}

// FullName is a check's name as GitHub gets it: with its namespace, when
// there is one.
func (c Config) FullName(name string) string {
	return c.NamespacePrefix() + name
}

// NamespacePrefix is what a namespace puts in front of a name.
func (c Config) NamespacePrefix() string {
	if c.Namespace == "" {
		return ""
	}

	return c.Namespace + c.Separator
}

// ToolCategoryPrefix is what a namespace puts in front of a tool's own
// code-scanning id: always with a /, since code scanning takes the category
// to end at the id's last one, and to be empty without one.
func (c Config) ToolCategoryPrefix() string {
	if c.Namespace == "" {
		return ""
	}

	return c.Namespace + "/"
}

// JobDir is the directory of this job's state: its namespace's, when there
// is one, else JobRoot.
func (c Config) JobDir() string {
	if c.Namespace == "" {
		return c.JobRoot()
	}

	return filepath.Join(c.NamespacesDir(), values.EscapeNamespace(c.Namespace))
}

// NamespacesDir holds a directory for each of the job's namespaces.
func (c Config) NamespacesDir() string { return filepath.Join(c.JobRoot(), "ns") }

// JobRoot is this job's directory in the state directory.
func (c Config) JobRoot() string {
	name := localJobDir
	if c.Actions && c.RunID != "" {
		name = sanitize(c.RunID + "-" + orDefault(c.RunAttempt, "1") + "-" + orDefault(c.Job, "job"))
	}

	return filepath.Join(c.StateDir(), name)
}

func validRepository(s string) bool {
	owner, name, ok := strings.Cut(s, "/")
	return ok && owner != "" && name != "" && !strings.Contains(name, "/")
}

// ParseBool reads a boolean: 1, true, yes, on or t, and 0, false, no, off
// or f, in any case. Empty is false.
func ParseBool(s string) (bool, bool) {
	switch strings.ToLower(s) {
	case "", "0", "false", "no", "off":
		return false, true
	case "1", "true", "yes", "on":
		return true, true
	}

	if b, err := strconv.ParseBool(s); err == nil {
		return b, true
	}

	return false, false
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}

	return v
}

// sanitize keeps a path component to characters safe in any file system.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, s)
}
