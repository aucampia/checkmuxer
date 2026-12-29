package config_test

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/config"
)

func env(kv map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := kv[k]
		return v, ok
	}
}

func actionsEnv(extra map[string]string) map[string]string {
	kv := map[string]string{
		"GITHUB_ACTIONS":      "true",
		"GITHUB_REPOSITORY":   "aucampia/checkmuxer",
		"GITHUB_RUN_ID":       "42",
		"GITHUB_RUN_ATTEMPT":  "2",
		"GITHUB_JOB":          "validate",
		"GITHUB_TOKEN":        "ghs_actions",
		"CHECKMUXER_HEAD_SHA": "0123456789abcdef0123456789abcdef01234567",
		"RUNNER_TEMP":         "/runner/_temp",
	}
	maps.Copy(kv, extra)

	return kv
}

func TestLoadDefaults(t *testing.T) {
	t.Parallel()

	cfg, warnings := config.Load(env(nil))
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}

	if cfg.ReportingEnabled() {
		t.Error("reporting enabled outside Actions")
	}

	if cfg.APIURL != "https://api.github.com" || cfg.ServerURL != "https://github.com" {
		t.Errorf("urls = %q, %q", cfg.APIURL, cfg.ServerURL)
	}

	if got, want := cfg.JobDir(), filepath.Join(".cache/checkmuxer", "local"); got != want {
		t.Errorf("JobDir() = %q, want %q", got, want)
	}
}

func TestReportingEnabled(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"actions with token", actionsEnv(nil), true},
		{"not actions", actionsEnv(map[string]string{"GITHUB_ACTIONS": "false"}), false},
		{"no head sha", actionsEnv(map[string]string{"CHECKMUXER_HEAD_SHA": ""}), false},
		{"no repository", actionsEnv(map[string]string{"GITHUB_REPOSITORY": ""}), false},
		{"bad repository", actionsEnv(map[string]string{"GITHUB_REPOSITORY": "no-slash"}), false},
		{"no credential", actionsEnv(map[string]string{"GITHUB_TOKEN": ""}), false},
		{"no credential, dry run", actionsEnv(map[string]string{"GITHUB_TOKEN": "", "CHECKMUXER_DRY_RUN": "1"}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, _ := config.Load(env(tt.env))
			if got := cfg.ReportingEnabled(); got != tt.want {
				t.Errorf("ReportingEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCredentialPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		env  map[string]string
		want config.CredentialKind
	}{
		{"github token", actionsEnv(nil), config.CredentialGitHubToken},
		{"app over github token", actionsEnv(map[string]string{
			"CHECKMUXER_APP_CLIENT_ID": "Iv1.x", "CHECKMUXER_APP_PRIVATE_KEY": "pem",
		}), config.CredentialApp},
		{"checkmuxer token over app", actionsEnv(map[string]string{
			"CHECKMUXER_TOKEN": "t", "CHECKMUXER_APP_CLIENT_ID": "Iv1.x", "CHECKMUXER_APP_PRIVATE_KEY": "pem",
		}), config.CredentialCheckmuxerToken},
		{"half an app", actionsEnv(map[string]string{"CHECKMUXER_APP_CLIENT_ID": "Iv1.x"}), config.CredentialGitHubToken},
		{"none", actionsEnv(map[string]string{"GITHUB_TOKEN": ""}), config.CredentialNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, _ := config.Load(env(tt.env))
			if got := cfg.Credential(); got != tt.want {
				t.Errorf("Credential() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHalfAnAppWarns(t *testing.T) {
	t.Parallel()

	_, warnings := config.Load(env(actionsEnv(map[string]string{"CHECKMUXER_APP_PRIVATE_KEY": "pem"})))
	if len(warnings) != 1 || !strings.Contains(warnings[0], "only one of") {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestDryRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value    string
		want     bool
		warnings int
	}{
		{"", false, 0},
		{"0", false, 0},
		{"false", false, 0},
		{"1", true, 0},
		{"TRUE", true, 0},
		{"yes", true, 0},
		{"maybe", true, 1},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()

			cfg, warnings := config.Load(env(map[string]string{"CHECKMUXER_DRY_RUN": tt.value}))
			if cfg.DryRun != tt.want || len(warnings) != tt.warnings {
				t.Errorf("DryRun = %v with warnings %v, want %v with %d", cfg.DryRun, warnings, tt.want, tt.warnings)
			}
		})
	}
}

func TestSARIFRef(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"refs/pull/7/merge": "refs/pull/7/head",
		"refs/heads/main":   "refs/heads/main",
		"refs/pull/7/head":  "refs/pull/7/head",
		"":                  "",
	}
	for ref, want := range tests {
		cfg, _ := config.Load(env(map[string]string{"GITHUB_REF": ref}))
		if got := cfg.SARIFRef(); got != want {
			t.Errorf("SARIFRef() for %q = %q, want %q", ref, got, want)
		}
	}
}

func TestDetailsURL(t *testing.T) {
	t.Parallel()

	cfg, _ := config.Load(env(actionsEnv(map[string]string{"GITHUB_SERVER_URL": "https://ghe.example/"})))
	if got, want := cfg.DetailsURL(), "https://ghe.example/aucampia/checkmuxer/actions/runs/42/attempts/2"; got != want {
		t.Errorf("DetailsURL() = %q, want %q", got, want)
	}

	cfg, _ = config.Load(env(nil))
	if got := cfg.DetailsURL(); got != "" {
		t.Errorf("DetailsURL() without a run = %q", got)
	}
}

func TestStateDir(t *testing.T) {
	t.Parallel()

	cfg, _ := config.Load(env(actionsEnv(nil)))
	if got, want := cfg.JobDir(), filepath.Join("/runner/_temp/checkmuxer", "42-2-validate"); got != want {
		t.Errorf("JobDir() = %q, want %q", got, want)
	}

	cfg, _ = config.Load(env(actionsEnv(map[string]string{
		"CHECKMUXER_STATE_DIR": "/srv/workspace/.cache/checkmuxer",
		"GITHUB_JOB":           "a/b c",
	})))
	if got, want := cfg.JobDir(), filepath.Join("/srv/workspace/.cache/checkmuxer", "42-2-a_b_c"); got != want {
		t.Errorf("JobDir() = %q, want %q", got, want)
	}
}

func TestOwnerName(t *testing.T) {
	t.Parallel()

	cfg, _ := config.Load(env(actionsEnv(nil)))
	if cfg.Owner() != "aucampia" || cfg.Name() != "checkmuxer" {
		t.Errorf("Owner(), Name() = %q, %q", cfg.Owner(), cfg.Name())
	}
}
