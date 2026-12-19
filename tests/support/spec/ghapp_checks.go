package spec

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// AppIdentity is an app as its credentials and the App record name it.
type AppIdentity struct {
	ID       int64
	Slug     string
	ClientID string
	Owner    string
}

// The apps of the world, as their credentials name them.
var (
	UserApp = AppIdentity{ID: UserAppID, Slug: UserAppSlug, ClientID: UserAppClientID, Owner: AppUser}
	OrgApp  = AppIdentity{ID: OrgAppID, Slug: OrgAppSlug, ClientID: OrgAppClientID, Owner: AppOrg}
)

// NewApp is the app the manifest flow registers for owner.
func NewApp(owner string) AppIdentity {
	return AppIdentity{ID: NewAppID, Slug: NewAppSlug, ClientID: NewAppClientID, Owner: owner}
}

// CredsProblems says what keeps a workflow in repo from using app's
// credentials, as "A repository given the app sees credentials it can use"
// (B7) says: the app is installed on it, and it sees, its own or its
// organization's, all four variables
// and the secret, naming app, with the fingerprint naming the key in the
// secret, which is one of the app's keys on GitHub. None when it can use
// them.
func (w *AppWorld) CredsProblems(repo string, app AppIdentity) []string {
	secrets, vars := w.Fake.SeenBy(repo)

	var out []string

	if !w.installedOn(repo, app) {
		out = append(out, fmt.Sprintf("app %d isn't installed on %s", app.ID, repo))
	}

	want := map[string]string{VarID: strconv.FormatInt(app.ID, 10), VarClientID: app.ClientID, VarSlug: app.Slug}
	for _, name := range AppVars() {
		got, ok := vars[name]

		switch {
		case !ok:
			out = append(out, fmt.Sprintf("%s sees no %s", repo, name))
		case name != VarFingerprint && got != want[name]:
			out = append(out, fmt.Sprintf("%s sees %s=%s, want %s", repo, name, got, want[name]))
		}
	}

	secret, ok := secrets[SecretKey]
	if !ok {
		return append(out, fmt.Sprintf("%s sees no %s", repo, SecretKey))
	}

	fp, ok := PEMFingerprint(secret)
	if !ok {
		return append(out, fmt.Sprintf("%s sees a %s that isn't a private key", repo, SecretKey))
	}

	pub, _ := pemPublicKey(secret)
	if !slices.ContainsFunc(w.Fake.AppKeys(app.ID), func(k *rsa.PublicKey) bool { return pub.Equal(k) }) {
		out = append(out, fmt.Sprintf("%s sees a %s with the key %s, which isn't one of app %d's", repo, SecretKey, fp, app.ID))
	}

	if got, seen := vars[VarFingerprint]; seen && got != fp {
		out = append(out, fmt.Sprintf("%s sees %s=%s, but its %s holds %s", repo, VarFingerprint, got, SecretKey, fp))
	}

	return out
}

// installedOn says whether an installation of app covers repo.
func (w *AppWorld) installedOn(repo string, app AppIdentity) bool {
	owner, _, _ := strings.Cut(repo, "/")

	for _, in := range w.Fake.Installations() {
		if in.AppID == app.ID && strings.EqualFold(in.Account, owner) &&
			(in.Selection == "all" || slices.ContainsFunc(in.Repos, func(r string) bool { return strings.EqualFold(r, repo) })) {
			return true
		}
	}

	return false
}

// WantUsableCreds fails the test unless each repo can use app's
// credentials, as CredsProblems says.
func (w *AppWorld) WantUsableCreds(t *testing.T, app AppIdentity, repos ...string) {
	t.Helper()

	for _, repo := range repos {
		for _, p := range w.CredsProblems(repo, app) {
			t.Error(p)
		}
	}
}

// RecordProblems says how the App record fails to hold app, as "A command
// that succeeds records the app" (B9) says it must after a command with
// --apply exits 0. None when it holds it.
func (w *AppWorld) RecordProblems(t *testing.T, app AppIdentity) []string {
	t.Helper()

	for _, a := range w.Record(t) {
		if a.ServerURL != AppServer || a.Owner != app.Owner {
			continue
		}

		if a.ID != app.ID || a.Slug != app.Slug || a.ClientID != app.ClientID {
			return []string{fmt.Sprintf("the App record holds app %d (%s, %s) for %s, want %d (%s, %s)",
				a.ID, a.Slug, a.ClientID, app.Owner, app.ID, app.Slug, app.ClientID)}
		}

		return nil
	}

	return []string{fmt.Sprintf("the App record holds no app of %s on %s", app.Owner, AppServer)}
}

// WantRecorded fails the test unless the App record holds app, as
// RecordProblems says.
func (w *AppWorld) WantRecorded(t *testing.T, app AppIdentity) {
	t.Helper()

	for _, p := range w.RecordProblems(t, app) {
		t.Error(p)
	}
}

// PEMFingerprint is the SHA-256 fingerprint, as GitHub shows it, of the
// RSA private key in PEM; false when it holds none.
func PEMFingerprint(data string) (string, bool) {
	pub, ok := pemPublicKey(data)
	if !ok {
		return "", false
	}

	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", false
	}

	sum := sha256.Sum256(der)

	return "SHA256:" + base64.StdEncoding.EncodeToString(sum[:]), true
}

// pemPublicKey is the public half of the RSA private key in PEM; false
// when it holds none.
func pemPublicKey(data string) (*rsa.PublicKey, bool) {
	block, _ := pem.Decode([]byte(data))
	if block == nil {
		return nil, false
	}

	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return &key.PublicKey, true
	}

	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, false
	}

	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, false
	}

	return &key.PublicKey, true
}
