package spec_test

import (
	"encoding/json"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
	"github.com/aucampia/checkmuxer/tests/support/spec"
)

const manifestCode = "manifest-code"

var (
	openURL    = regexp.MustCompile(`Open (http://127\.0\.0\.1:\d+/) `)
	formAction = regexp.MustCompile(`action="([^"]+)"`)
	formValue  = regexp.MustCompile(`name="manifest" value="([^"]+)"`)
)

// manifest is the part of a GitHub App manifest the tests read.
//

type manifest struct {
	Name           string `json:"name"`
	Public         bool   `json:"public"`
	HookAttributes struct {
		Active bool `json:"active"`
	} `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"`
	DefaultPermissions map[string]string `json:"default_permissions"`
}

type registration struct {
	proc     *spec.Process
	fake     *githubfake.Server
	app      githubfake.ManifestApp
	config   string
	action   *url.URL
	manifest manifest
}

// startSetup starts github app setup with args and plays the browser up to
// GitHub's form: it opens the local page and reads the form it would post.
func startSetup(t *testing.T, opts spec.Options, args ...string) *registration {
	t.Helper()

	key, _ := spec.Apps(t)
	reg := &registration{
		app:    githubfake.ManifestApp{Code: manifestCode, ID: 7, Slug: "checkmuxer-spec", ClientID: "Iv23registered", PEM: key.KeyPEM},
		config: t.TempDir(),
	}
	reg.fake = githubfaketest.New(t, githubfake.Config{Manifest: &reg.app})

	opts.Env = spec.LocalEnv(t).With(
		"GITHUB_API_URL", reg.fake.URL(),
		"GITHUB_SERVER_URL", "https://github.example",
		"XDG_CONFIG_HOME", reg.config,
	)
	reg.proc = spec.StartCheckmuxer(t, opts, append([]string{"github", "app", "setup", "--no-browser"}, args...)...)
	start := reg.proc.WaitForStderr(t, openURL)[1]

	page, status := get(t, start)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", start, status, page)
	}

	action, err := url.Parse(html.UnescapeString(formAction.FindStringSubmatch(page)[1]))
	if err != nil {
		t.Fatal(err)
	}

	reg.action = action

	if err := json.Unmarshal([]byte(html.UnescapeString(formValue.FindStringSubmatch(page)[1])), &reg.manifest); err != nil {
		t.Fatalf("the manifest isn't JSON: %v\n%s", err, page)
	}

	return reg
}

// returnFromGitHub plays GitHub sending the browser back with code and state.
func (reg *registration) returnFromGitHub(t *testing.T, state string) int {
	t.Helper()

	redirect, err := url.Parse(reg.manifest.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}

	redirect.RawQuery = url.Values{"code": {manifestCode}, "state": {state}}.Encode()
	_, status := get(t, redirect.String())

	return status
}

func (reg *registration) finish(t *testing.T) spec.Result {
	t.Helper()

	if status := reg.returnFromGitHub(t, reg.action.Query().Get("state")); status != http.StatusOK {
		t.Fatalf("the callback = %d", status)
	}

	return reg.proc.Wait()
}

func get(t *testing.T, u string) (string, int) {
	t.Helper()

	resp, err := http.Get(u) //nolint:gosec,noctx // The test's own local URL.
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return string(body), resp.StatusCode
}

// ghStub puts a gh on PATH that appends its arguments and stdin to a log.
func ghStub(t *testing.T) (string, string) {
	t.Helper()

	dir := t.TempDir()
	log := filepath.Join(dir, "gh.log")
	script := "#!/bin/sh\n{ echo \"args: $*\"; echo \"stdin: $(cat)\"; } >> " + log + "\n"

	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil { //nolint:gosec // An executable stub.
		t.Fatal(err)
	}

	return dir, log
}

func TestGitHubAppSetupRegistersTheAppAndPrintsTheCommands(t *testing.T) {
	t.Parallel()

	ghDir, ghLog := ghStub(t)
	reg := startSetup(t, spec.Options{Path: []string{ghDir}}, "--repo", "octo/repo")

	if got := reg.action.Scheme + "://" + reg.action.Host + reg.action.Path; got != "https://github.example/settings/apps/new" {
		t.Errorf("form action = %s", reg.action)
	}

	if len(reg.action.Query().Get("state")) < 32 {
		t.Errorf("state = %q, want an unguessable one", reg.action.Query().Get("state"))
	}

	m := reg.manifest
	if !regexp.MustCompile(`^checkmuxer-[0-9a-f]{6}$`).MatchString(m.Name) {
		t.Errorf("name = %v", m.Name)
	}

	if m.Public || m.HookAttributes.Active {
		t.Errorf("the app is public or has a webhook: %+v", m)
	}

	if !strings.HasPrefix(m.RedirectURL, "http://127.0.0.1:") {
		t.Errorf("redirect_url = %v", m.RedirectURL)
	}

	if want := map[string]string{"checks": "write", "metadata": "read", "security_events": "write"}; !maps.Equal(m.DefaultPermissions, want) {
		t.Errorf("default_permissions = %v, want %v", m.DefaultPermissions, want)
	}

	res := reg.finish(t)
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	keyFile := filepath.Join(reg.config, "checkmuxer", "checkmuxer-spec.private-key.pem")

	info, err := os.Stat(keyFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %s: %v, %v", keyFile, info, err)
	}

	if key, _ := os.ReadFile(keyFile); string(key) != reg.app.PEM {
		t.Error("the key file isn't the app's key")
	}

	for _, want := range []string{
		"https://github.example/apps/checkmuxer-spec/installations/new",
		"gh variable set CHECKMUXER_APP_CLIENT_ID --repo octo/repo --body Iv23registered\n",
		"gh secret set CHECKMUXER_APP_PRIVATE_KEY --repo octo/repo < " + keyFile + "\n",
	} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, res.Stdout)
		}
	}

	if _, err := os.Stat(ghLog); err == nil {
		t.Error("ran gh without --apply")
	}
}

func TestGitHubAppSetupForAnOrganization(t *testing.T) {
	t.Parallel()

	reg := startSetup(t, spec.Options{}, "--org", "acme")

	if reg.action.Path != "/organizations/acme/settings/apps/new" || reg.manifest.Name != "checkmuxer-acme" {
		t.Errorf("form action = %s, name = %v", reg.action, reg.manifest.Name)
	}

	res := reg.finish(t)
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	// Without --repo, the commands have a placeholder to replace.
	for _, want := range []string{"with OWNER/NAME replaced", "--repo OWNER/NAME --body Iv23registered"} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, res.Stdout)
		}
	}
}

func TestGitHubAppSetupRefusesAReturnFromAnotherRegistration(t *testing.T) {
	t.Parallel()

	reg := startSetup(t, spec.Options{})

	if status := reg.returnFromGitHub(t, "not-the-state"); status != http.StatusBadRequest {
		t.Errorf("a wrong state = %d, want 400", status)
	}

	if len(reg.fake.Requests()) != 0 {
		t.Errorf("converted a code with the wrong state: %+v", reg.fake.Requests())
	}

	if res := reg.finish(t); res.ExitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}
}

func TestGitHubAppSetupApplyRunsTheGhCommands(t *testing.T) {
	t.Parallel()

	ghDir, ghLog := ghStub(t)
	reg := startSetup(t, spec.Options{Path: []string{ghDir}}, "--repo", "octo/repo", "--repo", "octo/other", "--apply")

	if res := reg.finish(t); res.ExitCode != 0 {
		t.Fatalf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	log, err := os.ReadFile(ghLog)
	if err != nil {
		t.Fatal(err)
	}

	key := strings.TrimSuffix(reg.app.PEM, "\n")
	want := "args: variable set CHECKMUXER_APP_CLIENT_ID --repo octo/repo --body Iv23registered\nstdin: \n" +
		"args: secret set CHECKMUXER_APP_PRIVATE_KEY --repo octo/repo\nstdin: " + key + "\n" +
		"args: variable set CHECKMUXER_APP_CLIENT_ID --repo octo/other --body Iv23registered\nstdin: \n" +
		"args: secret set CHECKMUXER_APP_PRIVATE_KEY --repo octo/other\nstdin: " + key + "\n"

	if string(log) != want {
		t.Errorf("gh got:\n%s\nwant:\n%s", log, want)
	}
}

func TestGitHubAppSetupApplyNeedsARepo(t *testing.T) {
	t.Parallel()

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "github", "app", "setup", "--no-browser", "--apply")

	if res.ExitCode == 0 || !strings.Contains(res.Stderr, "--apply needs at least one --repo") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}
}

func TestGitHubAppSetupNeverOverwritesAKey(t *testing.T) {
	t.Parallel()

	keyFile := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(keyFile, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	res := spec.Checkmuxer(t, spec.Options{Env: spec.LocalEnv(t)}, "github", "app", "setup", "--no-browser", "--key-file", keyFile)

	if res.ExitCode == 0 || !strings.Contains(res.Stderr, keyFile+" already exists") || strings.Contains(res.Stderr, "Open ") {
		t.Errorf("exit code = %d, stderr = %s", res.ExitCode, res.Stderr)
	}

	if got, _ := os.ReadFile(keyFile); string(got) != "keep me" {
		t.Errorf("key file = %q, overwritten", got)
	}
}
