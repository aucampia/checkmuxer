package config_test

import (
	"path/filepath"
	"testing"

	"github.com/aucampia/checkmuxer/internal/config"
)

func TestCredentialKindString(t *testing.T) {
	t.Parallel()

	for kind, want := range map[config.CredentialKind]string{
		config.CredentialNone:            "none",
		config.CredentialCheckmuxerToken: "CHECKMUXER_TOKEN",
		config.CredentialApp:             "GitHub App",
		config.CredentialGitHubToken:     "GITHUB_TOKEN",
		config.CredentialKind(99):        "none",
	} {
		if got := kind.String(); got != want {
			t.Errorf("CredentialKind(%d) = %q, want %q", int(kind), got, want)
		}
	}
}

func TestCredentialNeedsBothHalvesOfAnApp(t *testing.T) {
	t.Parallel()

	for _, cfg := range []config.Config{{AppClientID: "Iv1.x"}, {AppPrivateKey: "pem"}} {
		if got := cfg.Credential(); got != config.CredentialNone {
			t.Errorf("Credential() of %+v = %v", cfg, got)
		}
	}
}

func TestRepositoryMustBeOwnerAndName(t *testing.T) {
	t.Parallel()

	for _, repo := range []string{"owner/", "/name", "a/b/c"} {
		cfg, warnings := config.Load(env(actionsEnv(map[string]string{"GITHUB_REPOSITORY": repo})))
		if cfg.Repository != "" || cfg.ReportingEnabled() || len(warnings) != 1 {
			t.Errorf("GITHUB_REPOSITORY=%q: repository %q, warnings %v", repo, cfg.Repository, warnings)
		}
	}
}

func TestDryRunOtherSpellings(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]bool{"no": false, "off": false, "on": true, "f": false, "t": true} {
		cfg, warnings := config.Load(env(map[string]string{"CHECKMUXER_DRY_RUN": value}))
		if cfg.DryRun != want || len(warnings) != 0 {
			t.Errorf("CHECKMUXER_DRY_RUN=%q: DryRun %v, warnings %v", value, cfg.DryRun, warnings)
		}
	}
}

func TestWithoutRunDetails(t *testing.T) {
	t.Parallel()

	cfg, _ := config.Load(env(actionsEnv(map[string]string{"GITHUB_RUN_ATTEMPT": ""})))
	if got, want := cfg.DetailsURL(), "https://github.com/aucampia/checkmuxer/actions/runs/42"; got != want {
		t.Errorf("DetailsURL() without an attempt = %q, want %q", got, want)
	}

	cfg, _ = config.Load(env(actionsEnv(map[string]string{"GITHUB_RUN_ID": "", "RUNNER_TEMP": ""})))
	if got := cfg.DetailsURL(); got != "" {
		t.Errorf("DetailsURL() without a run id = %q", got)
	}

	if got, want := cfg.JobDir(), filepath.Join(".cache/checkmuxer", "local"); got != want {
		t.Errorf("JobDir() without a run id or RUNNER_TEMP = %q, want %q", got, want)
	}
}

func TestJobDirKeepsOnlySafeCharacters(t *testing.T) {
	t.Parallel()

	cfg, _ := config.Load(env(actionsEnv(map[string]string{"GITHUB_JOB": "Az_0.9-{[:é"})))
	if got, want := filepath.Base(cfg.JobDir()), "42-2-Az_0.9-____"; got != want {
		t.Errorf("JobDir() base = %q, want %q", got, want)
	}
}
