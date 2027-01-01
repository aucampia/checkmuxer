package spec

import (
	"bufio"
	"cmp"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/aucampia/checkmuxer/internal/githubfake"
	"github.com/aucampia/checkmuxer/internal/githubfake/githubfaketest"
)

// The accounts, repositories and apps of the fake GitHub the `github app`
// spec tests run against.
const (
	AppHost   = "github.example"
	AppServer = "https://" + AppHost
	// AppUser is gh's user, with the repositories UserRepo and UserSite.
	AppUser = "octo-user"
	// OtherUser is another personal account.
	OtherUser = "someone-else"
	UserRepo  = AppUser + "/tools"
	UserSite  = AppUser + "/site"
	// AppOrg is an organization on a paid plan, with OrgRepo and OrgSite.
	AppOrg  = "acme"
	OrgRepo = AppOrg + "/api"
	OrgSite = AppOrg + "/web"
	// FreeOrg is an organization on GitHub Free, with FreeRepo, private,
	// and FreeSite, public.
	FreeOrg  = "freeco"
	FreeRepo = FreeOrg + "/app"
	FreeSite = FreeOrg + "/docs"

	// UserAppID and the rest are the user's app, whose first key is
	// Keys(t)[0]; OrgAppID and the rest are AppOrg's, whose key is Keys(t)[1].
	UserAppID       = 11
	UserAppSlug     = "checkmuxer-octo"
	UserAppClientID = "Iv23octo"
	OrgAppID        = 22
	OrgAppSlug      = "checkmuxer-acme"
	OrgAppClientID  = "Iv23acme"
)

const (
	visPrivate = "private"
	visPublic  = "public"
	orgType    = "Organization"
	githubCmd  = "github"
)

// AppWorld is the fake GitHub for the `github app` commands, and the
// environment to run them in.
type AppWorld struct {
	Fake *githubfake.Server
	Env  Env
	// Keys are the keys the tests use; the user's app has Keys[0] and
	// Keys[2], the organization's app Keys[1].
	Keys [4]App
	dir  string
	// dataDir is the data directory, $XDG_DATA_HOME/checkmuxer unless
	// OnSecondHost gives it as --data-dir.
	dataDir string
	// workDir is the working directory commands run in; the test's when
	// empty.
	workDir string
	// arg0 is how commands run checkmuxer; Binary when empty.
	arg0 string
}

// WorldOptions change the world.
type WorldOptions struct {
	// Manifest is an app the manifest flow registers.
	Manifest *githubfake.ManifestApp
	// ExtraApps are more apps.
	ExtraApps []githubfake.App
	// ExtraRepos are more repositories of AppUser.
	ExtraRepos []githubfake.Repo
	// ExtraOrgRepos are more repositories of AppOrg.
	ExtraOrgRepos []githubfake.Repo
	// OrgMember makes gh's user a member of AppOrg, not an owner.
	OrgMember bool
}

// NewAppWorld starts the fake with the accounts and apps above, and gives
// the environment that runs checkmuxer's `github app` commands against it
// through the gh stub, with a data directory, download directory and
// browser of the test's own. Nothing is installed, and no secret or
// variable set.
func NewAppWorld(t *testing.T, opts WorldOptions) *AppWorld {
	t.Helper()

	keys := Keys(t)
	// The directory as the system resolves it, which checkmuxer prints.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	w := &AppWorld{Keys: keys, dir: dir}

	cfg := githubfake.Config{
		User: AppUser,
		Accounts: []githubfake.Account{
			{Login: AppUser, ID: 10, Type: "User", Repos: []githubfake.Repo{
				{Name: "tools", ID: 101, Visibility: visPrivate},
				{Name: "site", ID: 102, Visibility: visPublic},
			}},
			{Login: AppOrg, ID: 20, Type: orgType, Plan: "team", Repos: []githubfake.Repo{
				{Name: "api", ID: 201, Visibility: visPrivate},
				{Name: "web", ID: 202, Visibility: visPublic},
			}},
			{Login: FreeOrg, ID: 30, Type: orgType, Plan: "free", Repos: []githubfake.Repo{
				{Name: strings.TrimPrefix(FreeRepo, FreeOrg+"/"), ID: 301, Visibility: visPrivate},
				{Name: "docs", ID: 302, Visibility: visPublic},
			}},
			{Login: OtherUser, ID: 40, Type: "User"},
		},
		Apps: append([]githubfake.App{
			{ID: UserAppID, Slug: UserAppSlug, ClientID: UserAppClientID, Owner: AppUser, OwnerType: "User", Keys: PublicKeys(keys[0], keys[2])},
			{ID: OrgAppID, Slug: OrgAppSlug, ClientID: OrgAppClientID, Owner: AppOrg, OwnerType: orgType, Keys: PublicKeys(keys[1])},
		}, opts.ExtraApps...),
		Manifest: opts.Manifest,
	}

	cfg.Accounts[0].Repos = append(cfg.Accounts[0].Repos, opts.ExtraRepos...)
	cfg.Accounts[1].Repos = append(cfg.Accounts[1].Repos, opts.ExtraOrgRepos...)
	cfg.Accounts[1].Member = opts.OrgMember
	w.Fake = githubfaketest.New(t, cfg)

	for _, d := range []string{"data", "downloads", "home", "given"} {
		if err := os.MkdirAll(filepath.Join(w.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	browser := filepath.Join(w.dir, "browser")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + filepath.Join(w.dir, "browser.log") + "\n"

	if err := os.WriteFile(browser, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	w.Env = Env{
		stateDirVar:                t.TempDir(),
		homeVar:                    filepath.Join(w.dir, "home"),
		"GH_HOST":                  AppHost,
		"GITHUB_API_URL":           w.Fake.URL(),
		"CHECKMUXER_SPEC_GH_LOG":   filepath.Join(w.dir, "gh.log"),
		"CHECKMUXER_SPEC_GH_HOSTS": AppHost,
		"CHECKMUXER_SPEC_GH_LOGIN": AppUser,
		"XDG_DATA_HOME":            filepath.Join(w.dir, "data"),
		"XDG_DOWNLOAD_DIR":         filepath.Join(w.dir, "downloads"),
		"BROWSER":                  browser,
		// Keeps the tests off Linux's real system keyring. macOS's keychain
		// isn't reached this way, so tests there can use it.
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + filepath.Join(w.dir, "no-dbus"),
	}

	w.dataDir = filepath.Join(w.Env["XDG_DATA_HOME"], "checkmuxer")

	return w
}

// PublicKeys are the keys' public halves, as an app on the fake has them.
func PublicKeys(keys ...App) []*rsa.PublicKey {
	out := make([]*rsa.PublicKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, &k.Key.PublicKey)
	}

	return out
}

// Options runs a command in the world, with the gh stub first on PATH.
func (w *AppWorld) Options() Options {
	return Options{Env: w.Env, Dir: w.workDir, Path: []string{ghStubDir}}
}

// Elsewhere is the world with commands run from a directory outside any
// repository.
func (w *AppWorld) Elsewhere(t *testing.T) *AppWorld {
	t.Helper()

	dir := filepath.Join(w.dir, "elsewhere")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	return w.In(dir)
}

// Bare is the world as a command printed for the operator finds it: run
// from a directory outside any repository, with nothing in the environment
// that names the host or the data directory, HOME an empty directory, and
// gh logged in to github.com too. Only what the command itself says,
// then, selects the host and the App record.
func (w *AppWorld) Bare(t *testing.T) *AppWorld {
	t.Helper()

	e := w.Elsewhere(t)

	if err := os.MkdirAll(w.BareHome(), 0o700); err != nil {
		t.Fatal(err)
	}

	e.Env = e.Env.With(
		homeVar, w.BareHome(),
		"GH_HOST", "",
		"XDG_DATA_HOME", "",
		"CHECKMUXER_DATA_DIR", "",
		"CHECKMUXER_SPEC_GH_HOSTS", "github.com,"+AppHost,
	)

	return e
}

// BareHome is the HOME of the world's Bare commands.
func (w *AppWorld) BareHome() string { return filepath.Join(w.dir, "bare-home") }

// In is the world with commands run in dir.
func (w *AppWorld) In(dir string) *AppWorld {
	e := *w
	e.workDir = dir

	return &e
}

// As is the world with checkmuxer run as arg0, such as ./checkmuxer from
// the directory Binary is in.
func (w *AppWorld) As(arg0 string) *AppWorld {
	e := *w
	e.arg0 = arg0

	return &e
}

// WorkDir is the working directory commands run in; the test's when
// empty.
func (w *AppWorld) WorkDir() string { return w.workDir }

// Suggests is how a command the world's commands suggest ends: with the
// host and data directory, so it acts on the same ones wherever it runs.
func (w *AppWorld) Suggests() string {
	return " --hostname " + AppHost + " --data-dir " + ShellWord(w.dataDir)
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// ShellWord is s as a suggested command prints it: bare when a shell takes
// it as it is, else in single quotes.
func ShellWord(s string) string {
	if plainShellWord.MatchString(s) {
		return s
	}

	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// OnSecondHost makes the world's host one gh isn't on by default: gh is
// logged in to github.com too, and GH_HOST is unset, so only --hostname,
// which the returned arguments end with, reaches it. Its data directory
// is likewise reached only by --data-dir, with XDG_DATA_HOME unset.
func (w *AppWorld) OnSecondHost(args []string) []string {
	delete(w.Env, "GH_HOST")
	delete(w.Env, "XDG_DATA_HOME")
	w.Env["CHECKMUXER_SPEC_GH_HOSTS"] = "github.com," + AppHost

	return append(args, "--hostname", AppHost, "--data-dir", w.dataDir)
}

// App runs `checkmuxer github app` with args.
func (w *AppWorld) App(t *testing.T, args ...string) Result {
	t.Helper()

	return Run(t, w.Options(), w.argv(args)...)
}

// StartApp starts `checkmuxer github app` with args.
func (w *AppWorld) StartApp(t *testing.T, args ...string) *Process {
	t.Helper()

	return Start(t, w.Options(), w.argv(args)...)
}

// StartAppIgnoringHangups is StartApp with SIGHUP ignored, as under nohup.
func (w *AppWorld) StartAppIgnoringHangups(t *testing.T, args ...string) *Process {
	t.Helper()

	return Start(t, w.Options(), append([]string{"sh", "-c", `trap '' HUP; exec "$0" "$@"`}, w.argv(args)...)...)
}

// StartAppIgnoringInterrupts is StartApp with SIGINT ignored, as a script's
// background job has it.
func (w *AppWorld) StartAppIgnoringInterrupts(t *testing.T, args ...string) *Process {
	t.Helper()

	return Start(t, w.Options(), append([]string{"sh", "-c", `trap '' INT; exec "$0" "$@"`}, w.argv(args)...)...)
}

func (w *AppWorld) argv(args []string) []string {
	return append([]string{cmp.Or(w.arg0, binary), githubCmd, "app"}, args...)
}

// DataDir is the data directory, $XDG_DATA_HOME/checkmuxer.
func (w *AppWorld) DataDir() string { return w.dataDir }

// Downloads is the download directory.
func (w *AppWorld) Downloads() string { return w.Env["XDG_DOWNLOAD_DIR"] }

// RecordPath is the App record's path.
func (w *AppWorld) RecordPath() string { return filepath.Join(w.DataDir(), "apps.yaml") }

// WriteRecord writes the App record.
func (w *AppWorld) WriteRecord(t *testing.T, content string) {
	t.Helper()

	if err := os.MkdirAll(w.DataDir(), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(w.RecordPath(), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// RecordedApp is an app in the App record, as the tests read it.
type RecordedApp struct {
	ServerURL  string `yaml:"server_url"`
	Owner      string `yaml:"owner"`
	OwnerType  string `yaml:"owner_type"`
	ID         int64  `yaml:"id"`
	Slug       string `yaml:"slug"`
	ClientID   string `yaml:"client_id"`
	KeyStore   string `yaml:"key_store"`
	KeyFile    string `yaml:"key_file"`
	Unfinished string `yaml:"unfinished"`
	Keys       []struct {
		Fingerprint string   `yaml:"fingerprint"`
		Stored      bool     `yaml:"stored"`
		Orphaned    bool     `yaml:"orphaned"`
		Holders     []string `yaml:"holders"`
	} `yaml:"keys"`
}

// Record reads the App record; nil when it isn't there.
func (w *AppWorld) Record(t *testing.T) []RecordedApp {
	t.Helper()

	data, err := os.ReadFile(w.RecordPath())
	if os.IsNotExist(err) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}

	var rec struct {
		Apps []RecordedApp `yaml:"apps"`
	}

	if err := yaml.Unmarshal(data, &rec); err != nil {
		t.Fatalf("the App record isn't YAML: %v\n%s", err, data)
	}

	return rec.Apps
}

// GHRun is one run of the gh stub.
type GHRun struct {
	Args   []string `json:"args"`
	GHHost string   `json:"gh_host"`
}

// Line is the run as a command line.
func (r GHRun) Line() string { return "gh " + strings.Join(r.Args, " ") }

// GHRuns are the gh stub's runs, in order.
func (w *AppWorld) GHRuns(t *testing.T) []GHRun {
	t.Helper()

	f, err := os.Open(w.Env["CHECKMUXER_SPEC_GH_LOG"])
	if os.IsNotExist(err) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var runs []GHRun

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)

	for sc.Scan() {
		var r GHRun
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}

		runs = append(runs, r)
	}

	return runs
}

// Changes are the requests to the fake that change something: any method
// but GET and HEAD, and but making an installation token, which only reads
// as the installation.
func (w *AppWorld) Changes() []githubfake.Request {
	var out []githubfake.Request

	for _, r := range w.Fake.Requests() {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !installationToken.MatchString(r.Path) {
			out = append(out, r)
		}
	}

	return out
}

var installationToken = regexp.MustCompile(`^/app/installations/\d+/access_tokens$`)

// Opened lists the browser's runs, each its arguments: those BROWSER gives,
// then the URL.
func (w *AppWorld) Opened(t *testing.T) []string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(w.dir, "browser.log"))
	if os.IsNotExist(err) {
		return nil
	}

	if err != nil {
		t.Fatal(err)
	}

	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// WriteKey writes key to a file of the test's own, mode 0600, in a
// directory of such files.
func (w *AppWorld) WriteKey(t *testing.T, name string, key App) string {
	t.Helper()

	path := filepath.Join(w.dir, "given", name)
	if err := os.WriteFile(path, []byte(key.KeyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// Fingerprint is the key's SHA-256 fingerprint, as GitHub shows it.
func Fingerprint(t *testing.T, key App) string {
	t.Helper()

	der, err := x509.MarshalPKIXPublicKey(&key.Key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	sum := sha256.Sum256(der)

	return "SHA256:" + base64.StdEncoding.EncodeToString(sum[:])
}
