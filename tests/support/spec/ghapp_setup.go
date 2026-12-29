package spec

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/githubfake"
)

// NewAppID and the rest are the app the manifest flow registers in the
// tests, whose key is Keys(t)[3].
const (
	NewAppID       = 33
	NewAppSlug     = "checkmuxer-new"
	NewAppClientID = "Iv23new"
	ManifestCode   = "manifest-code"
)

// The App's credentials, as a repository or organization holds them.
const (
	SecretKey      = "CHECKMUXER_APP_PRIVATE_KEY" //nolint:gosec // A secret's name.
	VarID          = "CHECKMUXER_APP_ID"
	VarClientID    = "CHECKMUXER_APP_CLIENT_ID"
	VarSlug        = "CHECKMUXER_APP_SLUG"
	VarFingerprint = "CHECKMUXER_APP_KEY_FINGERPRINT"
)

// AppVars are the App's variables, in the order they are set.
func AppVars() []string { return []string{VarID, VarClientID, VarSlug, VarFingerprint} }

var (
	openURL    = regexp.MustCompile(`registration page: (http://127\.0\.0\.1:\d+/)`)
	formAction = regexp.MustCompile(`action="([^"]+)"`)
	formValue  = regexp.MustCompile(`name="manifest" value="([^"]+)"`)
)

// Manifest is the part of a GitHub App manifest the tests read.
type Manifest struct {
	Name           string `json:"name"`
	Public         bool   `json:"public"`
	HookAttributes struct {
		Active bool `json:"active"`
	} `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"`
	DefaultPermissions map[string]string `json:"default_permissions"`
}

// Registration is a create or setup run, played up to GitHub's form.
type Registration struct {
	Proc     *Process
	World    *AppWorld
	Action   *url.URL
	Manifest Manifest
}

// StartRegistration starts `github app ARGS --no-browser` with a manifest
// flow that registers the app NewAppID for owner, and plays the browser up
// to GitHub's form: it opens the local page and reads the form it would
// post.
func StartRegistration(t *testing.T, owner, ownerType string, args ...string) *Registration {
	t.Helper()

	return startRegistration(t, "", owner, ownerType, args...)
}

// StartRegistrationWithBrowser is StartRegistration with BROWSER set to
// browser, and without --no-browser.
func StartRegistrationWithBrowser(t *testing.T, browser, owner, ownerType string, args ...string) *Registration {
	t.Helper()

	return startRegistration(t, browser, owner, ownerType, args...)
}

func startRegistration(t *testing.T, browser, owner, ownerType string, args ...string) *Registration {
	t.Helper()

	w := NewRegistrationWorld(t, owner, ownerType)
	w.Env["BROWSER"] = browser

	if browser == "" {
		args = append(args, "--no-browser")
	}

	return w.StartRegistration(t, args...)
}

// NewRegistrationWorld is a world whose manifest flow registers the app
// NewAppID for owner.
func NewRegistrationWorld(t *testing.T, owner, ownerType string) *AppWorld {
	t.Helper()

	return NewRegistrationWorldWith(t, owner, ownerType, nil)
}

// NewRegistrationWorldWith is NewRegistrationWorld with GitHub's answer to
// the manifest conversion changed by edit, such as to leave a field out.
func NewRegistrationWorldWith(t *testing.T, owner, ownerType string, edit func(*githubfake.ManifestApp)) *AppWorld {
	t.Helper()

	key := Keys(t)[3]
	m := &githubfake.ManifestApp{Code: ManifestCode, ID: NewAppID, Slug: NewAppSlug, ClientID: NewAppClientID, PEM: key.KeyPEM}
	if edit != nil {
		edit(m)
	}
	app := githubfake.App{
		ID: NewAppID, Slug: NewAppSlug, ClientID: NewAppClientID, Owner: owner, OwnerType: ownerType, Keys: PublicKeys(key),
	}

	return NewAppWorld(t, WorldOptions{Manifest: m, ExtraApps: []githubfake.App{app}})
}

// StartRegistration starts `github app ARGS` in a world from
// NewRegistrationWorld, and plays the browser up to GitHub's form: it
// opens the local page and reads the form it would post.
func (w *AppWorld) StartRegistration(t *testing.T, args ...string) *Registration {
	t.Helper()

	return w.PlayRegistration(t, w.StartApp(t, args...))
}

// PlayRegistration plays the browser up to GitHub's form for proc, a command
// started in this world.
func (w *AppWorld) PlayRegistration(t *testing.T, proc *Process) *Registration {
	t.Helper()

	return w.playRegistration(t, proc, proc.WaitForStderr(t, openURL)[1])
}

// RegisterOrEnd runs `github app ARGS` in a world from
// NewRegistrationWorld, registering the app if it opens the registration
// page, and waits for it to end.
func (w *AppWorld) RegisterOrEnd(t *testing.T, args ...string) Result {
	t.Helper()

	proc := w.StartApp(t, args...)
	if m := proc.WaitForStderrOrExit(t, openURL); m != nil {
		return w.playRegistration(t, proc, m[1]).Finish(t)
	}

	return proc.Wait()
}

// playRegistration plays the browser up to GitHub's form, from the local
// page at start.
func (w *AppWorld) playRegistration(t *testing.T, proc *Process, start string) *Registration {
	t.Helper()

	reg := &Registration{World: w, Proc: proc}

	page, status := get(t, start)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", start, status, page)
	}

	action, err := url.Parse(html.UnescapeString(formAction.FindStringSubmatch(page)[1]))
	if err != nil {
		t.Fatal(err)
	}

	reg.Action = action

	if err := json.Unmarshal([]byte(html.UnescapeString(formValue.FindStringSubmatch(page)[1])), &reg.Manifest); err != nil {
		t.Fatalf("the manifest isn't JSON: %v\n%s", err, page)
	}

	return reg
}

// ReturnFromGitHub plays GitHub sending the browser back with the code and
// state, and returns the local server's status.
func (reg *Registration) ReturnFromGitHub(t *testing.T, state string) int {
	t.Helper()

	redirect, err := url.Parse(reg.Manifest.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}

	redirect.RawQuery = url.Values{"code": {ManifestCode}, "state": {state}}.Encode()
	_, status := get(t, redirect.String())

	return status
}

// Register plays the operator registering the app on GitHub's form.
func (reg *Registration) Register(t *testing.T) {
	t.Helper()

	if status := reg.ReturnFromGitHub(t, reg.Action.Query().Get("state")); status != http.StatusOK {
		t.Fatalf("the callback = %d", status)
	}
}

// Finish registers the app and waits for the command to end.
func (reg *Registration) Finish(t *testing.T) Result {
	t.Helper()

	reg.Register(t)

	return reg.Proc.Wait()
}

func get(t *testing.T, u string) (string, int) {
	t.Helper()

	resp, err := http.Get(u) //nolint:gosec,noctx // The test's own local URL.
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	return string(body), resp.StatusCode
}

// KeyRecord is a key in an App record written by a test.
type KeyRecord struct {
	FP       string
	Stored   bool
	Orphaned bool
	Holders  []string
}

// AppRecord is an App record with one app on AppServer, as YAML.
func AppRecord(owner, ownerType string, id int64, slug, clientID, store, keyFile string, keys ...KeyRecord) string {
	var b strings.Builder

	fmt.Fprintf(&b, "apps:\n  - server_url: %s\n    owner: %s\n    owner_type: %s\n    id: %d\n    slug: %s\n    client_id: %s\n    key_store: %s\n",
		AppServer, owner, ownerType, id, slug, clientID, store)

	if keyFile != "" {
		fmt.Fprintf(&b, "    key_file: %s\n", keyFile)
	}

	b.WriteString("    keys:\n")

	for _, k := range keys {
		fmt.Fprintf(&b, "      - fingerprint: %s\n        stored: %t\n        orphaned: %t\n        holders: [%s]\n",
			k.FP, k.Stored, k.Orphaned, strings.Join(k.Holders, ", "))
	}

	return b.String()
}

// UserKeyFile is store file's default path for the user's app.
func (w *AppWorld) UserKeyFile() string {
	return filepath.Join(w.DataDir(), "keys", AppHost, AppUser+".private-key.pem")
}

// UserAppFileStore records the user's app with store file, its key
// Keys[0] in UserKeyFile, held by holders, and returns the file's path.
func (w *AppWorld) UserAppFileStore(t *testing.T, holders ...string) string {
	t.Helper()

	keyFile := w.UserKeyFile()
	if err := os.MkdirAll(filepath.Dir(keyFile), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(keyFile, []byte(w.Keys[0].KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	w.WriteRecord(t, AppRecord(AppUser, "user", UserAppID, UserAppSlug, UserAppClientID, "file", keyFile,
		KeyRecord{FP: Fingerprint(t, w.Keys[0]), Stored: true, Holders: holders}))

	return keyFile
}

// OrgAppOrgStore records the organization's app with store org, and gives
// the organization the app's secret, with key Keys[1], and variables, all
// visible to no repository yet.
func (w *AppWorld) OrgAppOrgStore(t *testing.T) {
	t.Helper()

	fp := Fingerprint(t, w.Keys[1])
	w.WriteRecord(t, AppRecord(AppOrg, "organization", OrgAppID, OrgAppSlug, OrgAppClientID, "org", "",
		KeyRecord{FP: fp, Holders: []string{AppOrg}}))
	w.SetOrgCreds(t)
}

// SetOrgCreds gives AppOrg its app's secret, with key Keys[1], and
// variables, all visible to no repository yet.
func (w *AppWorld) SetOrgCreds(t *testing.T) {
	t.Helper()

	w.Fake.SetOrgSecret(AppOrg, SecretKey, githubfake.OrgItem{Value: w.Keys[1].KeyPEM, Visibility: "selected"})

	for name, v := range AppVarValues(t, OrgAppID, OrgAppSlug, OrgAppClientID, w.Keys[1]) {
		w.Fake.SetOrgVariable(AppOrg, name, githubfake.OrgItem{Value: v, Visibility: "selected"})
	}
}

const unreadableBody = "Resource not accessible by personal access token"

// Unreadable makes GitHub refuse to read repo's secrets and variables.
func (w *AppWorld) Unreadable(repo string) {
	w.Fake.Fail(githubfake.Failure{
		Method: http.MethodGet, PathPrefix: "/repos/" + repo + "/actions/", Times: math.MaxInt,
		Status: http.StatusForbidden, Body: unreadableBody,
	})
}

// Hide makes repo answer 404 to a fine-grained token, gh's from then on, as
// GitHub does for a private repository such a token can't see.
func (w *AppWorld) Hide(repo string) {
	w.Env["CHECKMUXER_SPEC_GH_SCOPES"] = ""
	hidden := githubfake.Failure{PathPrefix: "/repos/" + repo + "/", Times: math.MaxInt, Status: http.StatusNotFound, Body: "Not Found"}
	w.Fake.Fail(hidden)

	hidden.PathPrefix, hidden.Path = "", "/repos/"+repo
	w.Fake.Fail(hidden)
}

// Select adds the repository id to each of org's selected secrets and
// variables, as another user would.
func (w *AppWorld) Select(org string, id int64) {
	if sec, ok := w.Fake.OrgSecret(org, SecretKey); ok && sec.Visibility == "selected" {
		sec.Repos = append(sec.Repos, id)
		w.Fake.SetOrgSecret(org, SecretKey, sec)
	}

	for _, name := range AppVars() {
		if v, ok := w.Fake.OrgVariable(org, name); ok && v.Visibility == "selected" {
			v.Repos = append(v.Repos, id)
			w.Fake.SetOrgVariable(org, name, v)
		}
	}
}

// RecordHolder adds repo to the App record's holders of key.
func (w *AppWorld) RecordHolder(t *testing.T, key App, repo string) {
	t.Helper()

	rec, err := ghapp.LockRecord(t.Context(), w.RecordPath(), func() {})
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := rec.Close(); err != nil {
			t.Error(err)
		}
	}()

	fp := Fingerprint(t, key)

	for i := range rec.Record.Apps {
		if a := rec.Record.Apps[i]; a.Key(fp) != nil {
			a.AddHolder(fp, repo)

			if err := rec.Save(); err != nil {
				t.Fatal(err)
			}

			return
		}
	}

	t.Fatalf("no app in the record has the key %s", fp)
}

// SetRepoCreds gives repo the app's variables and a secret with key, as an
// install would have.
func (w *AppWorld) SetRepoCreds(t *testing.T, repo string, id int64, slug, clientID string, key App) {
	t.Helper()

	w.Fake.SetRepoSecret(repo, SecretKey, key.KeyPEM)

	for name, v := range AppVarValues(t, id, slug, clientID, key) {
		w.Fake.SetRepoVariable(repo, name, v)
	}
}

// AppVarValues are the app's variables with key.
func AppVarValues(t *testing.T, id int64, slug, clientID string, key App) map[string]string {
	t.Helper()

	return map[string]string{
		VarID: strconv.FormatInt(id, 10), VarClientID: clientID, VarSlug: slug, VarFingerprint: Fingerprint(t, key),
	}
}
