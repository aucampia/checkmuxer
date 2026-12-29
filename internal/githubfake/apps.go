package githubfake

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/nacl/box"
)

// The parts of GitHub's API the `github app` commands use: accounts and
// their repositories, Actions secrets and variables of repositories and
// organizations, apps with their keys, and their installations.

// Account is a user or an organization, with its repositories.
type Account struct {
	Login string
	ID    int64
	// Type is "User" or "Organization".
	Type string
	// Plan is an organization's plan, such as "free" or "team"; empty
	// leaves it out of GET /orgs/ORG, as for a caller who isn't an owner.
	Plan string
	// Member says gh's user is a member of the organization, not an owner.
	Member bool
	Repos  []Repo
}

// Repo is a repository of an account.
type Repo struct {
	Name string
	ID   int64
	// Visibility is "public", "private" or "internal".
	Visibility string
	Archived   bool
	// NotAdmin says gh's user isn't an admin of it.
	NotAdmin bool
	// Unlisted leaves it out of its account's repository listing.
	Unlisted bool
}

// App is a registered GitHub App.
type App struct {
	ID       int64
	Slug     string
	ClientID string
	Owner    string
	// OwnerType is "User" or "Organization".
	OwnerType string
	Keys      []*rsa.PublicKey
}

// Installation is an app's installation on an account.
type Installation struct {
	ID      int64
	AppID   int64
	Account string
	// Selection is "all" or "selected".
	Selection string
	// Repos are the selected repositories' full names.
	Repos []string
}

// OrgItem is an organization's secret or variable.
type OrgItem struct {
	Value      string
	Visibility string
	Repos      []int64
}

type appState struct {
	App

	deleted bool
}

type ctxKey int

const appCtxKey ctxKey = 0

const (
	userType         = "User"
	selectionAll     = "all"
	visSelected      = "selected"
	installTokenBase = "ghs_installation_"
	orgType          = "Organization"
	kindVariables    = "variables"
	keyName          = "name"
	keyValue         = "value"
	keyVisibility    = "visibility"
	keyLogin         = "login"
	keyTotalCount    = "total_count"
	keyType          = "type"
)

func (s *Server) appsMode() bool { return len(s.cfg.Apps) > 0 || len(s.cfg.Accounts) > 0 }

func (s *Server) routeApps(mux *http.ServeMux) {
	mux.HandleFunc("GET /app", s.jwtAuth(s.getApp))
	mux.HandleFunc("GET /orgs/{org}/installation", s.jwtAuth(s.orgInstallation))
	mux.HandleFunc("DELETE /app/installations/{id}", s.jwtAuth(s.deleteInstallation))
	mux.HandleFunc("GET /installation/repositories", s.installationRepos)

	mux.HandleFunc("GET /users/{name}", s.userAuth(s.getUser))
	mux.HandleFunc("GET /orgs/{org}", s.userAuth(s.getOrg))
	mux.HandleFunc("GET /repos/{owner}/{repo}", s.userAuth(s.getRepo))
	mux.HandleFunc("GET /orgs/{org}/repos", s.userAuth(s.orgRepos))
	mux.HandleFunc("GET /user/repos", s.userAuth(s.userRepos))
	mux.HandleFunc("GET /user/memberships/orgs/{org}", s.userAuth(s.orgMembership))
	mux.HandleFunc("GET /orgs/{org}/installations", s.userAuth(s.orgInstallations))

	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/secrets/public-key", s.userAuth(s.repoPublicKey))
	mux.HandleFunc("GET /orgs/{org}/actions/secrets/public-key", s.userAuth(s.orgPublicKey))
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/secrets/{name}", s.userAuth(s.getRepoSecret))
	mux.HandleFunc("PUT /repos/{owner}/{repo}/actions/secrets/{name}", s.userAuth(s.putRepoSecret))
	mux.HandleFunc("DELETE /repos/{owner}/{repo}/actions/secrets/{name}", s.userAuth(s.deleteRepoSecret))
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/variables", s.userAuth(s.listRepoVars))
	mux.HandleFunc("GET /repos/{owner}/{repo}/actions/variables/{name}", s.userAuth(s.getRepoVar))
	mux.HandleFunc("POST /repos/{owner}/{repo}/actions/variables", s.userAuth(s.createRepoVar))
	mux.HandleFunc("PATCH /repos/{owner}/{repo}/actions/variables/{name}", s.userAuth(s.updateRepoVar))
	mux.HandleFunc("DELETE /repos/{owner}/{repo}/actions/variables/{name}", s.userAuth(s.deleteRepoVar))

	for _, kind := range []string{"secrets", kindVariables} {
		mux.HandleFunc("GET /orgs/{org}/actions/"+kind+"/{name}", s.userAuth(s.getOrgItem(kind)))
		mux.HandleFunc("DELETE /orgs/{org}/actions/"+kind+"/{name}", s.userAuth(s.deleteOrgItem(kind)))
		mux.HandleFunc("GET /orgs/{org}/actions/"+kind+"/{name}/repositories", s.userAuth(s.orgItemRepos(kind)))
		mux.HandleFunc("PUT /orgs/{org}/actions/"+kind+"/{name}/repositories", s.userAuth(s.setOrgItemRepos(kind)))
		mux.HandleFunc("PUT /orgs/{org}/actions/"+kind+"/{name}/repositories/{id}", s.userAuth(s.changeOrgItemRepo(kind, true)))
		mux.HandleFunc("DELETE /orgs/{org}/actions/"+kind+"/{name}/repositories/{id}", s.userAuth(s.changeOrgItemRepo(kind, false)))
	}

	mux.HandleFunc("PUT /orgs/{org}/actions/secrets/{name}", s.userAuth(s.putOrgSecret))
	mux.HandleFunc("GET /orgs/{org}/actions/variables", s.userAuth(s.listOrgVars))
	mux.HandleFunc("POST /orgs/{org}/actions/variables", s.userAuth(s.writeOrgVar(true)))
	mux.HandleFunc("PATCH /orgs/{org}/actions/variables/{name}", s.userAuth(s.writeOrgVar(false)))
}

func (s *Server) initApps() {
	s.apps = map[int64]*appState{}
	for _, a := range s.cfg.Apps {
		s.apps[a.ID] = &appState{App: a}
	}

	s.installations = map[int64]*Installation{}
	s.repoSecrets = map[string]map[string]string{}
	s.repoVars = map[string]map[string]string{}
	s.orgSecrets = map[string]map[string]*OrgItem{}
	s.orgVars = map[string]map[string]*OrgItem{}
	s.nextInstallation = 5000

	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		panic(fmt.Sprintf("githubfake: making the secrets' key pair: %v", err))
	}

	s.secretsPub, s.secretsPriv = pub, priv
}

// secretsKeyID is the id of the one public key every holder's secrets are
// encrypted with.
const secretsKeyID = "568250167242549743"

func (s *Server) writePublicKey(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]any{"key_id": secretsKeyID, "key": base64.StdEncoding.EncodeToString(s.secretsPub[:])})
}

func (s *Server) repoPublicKey(w http.ResponseWriter, r *http.Request) {
	if s.knownRepo(w, r) {
		s.writePublicKey(w)
	}
}

func (s *Server) orgPublicKey(w http.ResponseWriter, r *http.Request) {
	if s.knownOrg(w, r) {
		s.writePublicKey(w)
	}
}

// userAuth accepts any token that isn't a JWT, as gh's.
func (s *Server) userAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if !ok || strings.Count(token, ".") == 2 {
			writeError(w, http.StatusUnauthorized, "Bad credentials")
			return
		}

		h(w, r)
	}
}

// jwtAuth accepts a JWT signed by a key of one of the apps, issued by its
// client id or id, as GitHub does; a deleted app is 404.
func (s *Server) jwtAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if !ok || strings.Count(token, ".") != 2 {
			writeError(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
			return
		}

		var claims jwt.RegisteredClaims

		_, _, err := jwt.NewParser().ParseUnverified(token, &claims)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
			return
		}

		// DeleteApp and AddAppKey change the app as requests run, so what
		// is checked is read under the lock.
		s.mu.Lock()

		var (
			id      int64
			deleted bool
			keys    []*rsa.PublicKey
		)

		app := s.appByIssuer(claims.Issuer)
		if app != nil {
			id, deleted, keys = app.ID, app.deleted, slices.Clone(app.Keys)
		}

		s.mu.Unlock()

		if app == nil {
			writeError(w, http.StatusUnauthorized, "'Issuer' claim ('iss') must be an Integer")
			return
		}

		if deleted {
			writeError(w, http.StatusNotFound, "Integration not found")
			return
		}

		if !verifiedByAny(token, keys) {
			writeError(w, http.StatusUnauthorized, "A JSON web token could not be decoded")
			return
		}

		h(w, r.WithContext(context.WithValue(r.Context(), appCtxKey, id)))
	}
}

func verifiedByAny(token string, keys []*rsa.PublicKey) bool {
	for _, k := range keys {
		_, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return k, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuedAt(), jwt.WithExpirationRequired())
		if err == nil {
			return true
		}
	}

	return false
}

// appByIssuer must be called with mu held.
func (s *Server) appByIssuer(iss string) *appState {
	for _, a := range s.apps {
		if a.ClientID == iss || strconv.FormatInt(a.ID, 10) == iss {
			return a
		}
	}

	return nil
}

func callerApp(r *http.Request) int64 {
	id, _ := r.Context().Value(appCtxKey).(int64)

	return id
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	a := s.apps[callerApp(r)]
	s.mu.Unlock()

	notef(w, "app %s", a.Slug)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": a.ID, "slug": a.Slug, "client_id": a.ClientID,
		"owner": map[string]any{keyLogin: a.Owner, keyType: a.OwnerType},
	})
}

func installationJSON(in *Installation, accountType string) map[string]any {
	return map[string]any{
		"id": in.ID, "app_id": in.AppID, "repository_selection": in.Selection,
		"account": map[string]any{keyLogin: in.Account, keyType: accountType},
	}
}

// installationOf must be called with mu held.
func (s *Server) installationOf(appID int64, account string) *Installation {
	for _, in := range s.installations {
		if in.AppID == appID && strings.EqualFold(in.Account, account) {
			return in
		}
	}

	return nil
}

func (s *Server) orgInstallation(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	in := s.installationOf(callerApp(r), r.PathValue("org"))
	s.mu.Unlock()

	if in == nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	notef(w, "installation %d", in.ID)
	writeJSON(w, http.StatusOK, installationJSON(in, orgType))
}

// appRepoInstallation is GET /repos/OWNER/NAME/installation for the app
// that signed the call.
func (s *Server) appRepoInstallation(w http.ResponseWriter, r *http.Request) {
	full := r.PathValue("owner") + "/" + r.PathValue("repo")

	s.mu.Lock()
	in := s.installationOf(callerApp(r), r.PathValue("owner"))
	covers := in != nil && (in.Selection == selectionAll || slices.ContainsFunc(in.Repos, func(n string) bool { return strings.EqualFold(n, full) }))
	acct := s.account(r.PathValue("owner"))
	s.mu.Unlock()

	if !covers {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	typ := userType
	if acct != nil {
		typ = acct.Type
	}

	notef(w, "installation %d", in.ID)
	writeJSON(w, http.StatusOK, installationJSON(in, typ))
}

func (s *Server) deleteInstallation(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	s.mu.Lock()
	in := s.installations[id]
	ok = in != nil && in.AppID == callerApp(r)

	if ok {
		delete(s.installations, id)
	}
	s.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	notef(w, "uninstalled installation %d", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) appInstallationToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	s.mu.Lock()
	in := s.installations[id]
	s.mu.Unlock()

	if in == nil || in.AppID != callerApp(r) {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	notef(w, "installation token for installation %d", id)
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      installTokenBase + strconv.FormatInt(id, 10),
		"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
}

func (s *Server) installationRepos(w http.ResponseWriter, r *http.Request) {
	token, _ := bearer(r)
	idStr, ok := strings.CutPrefix(token, installTokenBase)

	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		ok = false
	}

	s.mu.Lock()
	in := s.installations[id]

	var names []string

	if in != nil {
		names = slices.Clone(in.Repos)
		if in.Selection == selectionAll {
			names = nil

			if acct := s.account(in.Account); acct != nil {
				for _, repo := range acct.Repos {
					names = append(names, acct.Login+"/"+repo.Name)
				}
			}
		}
	}
	s.mu.Unlock()

	if !ok || in == nil {
		writeError(w, http.StatusUnauthorized, "Bad credentials")
		return
	}

	repos := make([]map[string]any, 0, len(names))
	for _, n := range names {
		repos = append(repos, map[string]any{"full_name": n})
	}

	writeJSON(w, http.StatusOK, map[string]any{keyTotalCount: len(repos), "repositories": repos})
}

// account must be called with mu held, or with Accounts not changing,
// which they don't.
func (s *Server) account(login string) *Account {
	for i, a := range s.cfg.Accounts {
		if strings.EqualFold(a.Login, login) {
			return &s.cfg.Accounts[i]
		}
	}

	return nil
}

func (s *Server) repoOf(full string) (*Account, *Repo) {
	owner, name, _ := strings.Cut(full, "/")

	acct := s.account(owner)
	if acct == nil {
		return nil, nil
	}

	for i, repo := range acct.Repos {
		if strings.EqualFold(repo.Name, name) {
			return acct, &acct.Repos[i]
		}
	}

	return acct, nil
}

func repoJSON(acct *Account, repo *Repo) map[string]any {
	return map[string]any{
		"id": repo.ID, keyName: repo.Name, "full_name": acct.Login + "/" + repo.Name,
		"private": repo.Visibility != "public", keyVisibility: repo.Visibility, "archived": repo.Archived,
		"owner":       map[string]any{keyLogin: acct.Login, keyType: acct.Type, "id": acct.ID},
		"permissions": map[string]any{"admin": !repo.NotAdmin},
	}
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	acct := s.account(r.PathValue(keyName))
	if acct == nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{keyLogin: acct.Login, keyType: acct.Type, "id": acct.ID})
}

func (s *Server) getOrg(w http.ResponseWriter, r *http.Request) {
	acct := s.account(r.PathValue("org"))
	if acct == nil || acct.Type != orgType {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	org := map[string]any{keyLogin: acct.Login}
	if acct.Plan != "" {
		org["plan"] = map[string]any{keyName: acct.Plan}
	}

	writeJSON(w, http.StatusOK, org)
}

func (s *Server) getRepo(w http.ResponseWriter, r *http.Request) {
	acct, repo := s.repoOf(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if repo == nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	writeJSON(w, http.StatusOK, repoJSON(acct, repo))
}

func (s *Server) listRepos(w http.ResponseWriter, acct *Account) {
	out := make([]map[string]any, 0, len(acct.Repos))
	for i := range acct.Repos {
		if !acct.Repos[i].Unlisted {
			out = append(out, repoJSON(acct, &acct.Repos[i]))
		}
	}

	writeJSON(w, http.StatusOK, out)
}

func (s *Server) orgRepos(w http.ResponseWriter, r *http.Request) {
	acct := s.account(r.PathValue("org"))
	if acct == nil || acct.Type != orgType {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	s.listRepos(w, acct)
}

func (s *Server) orgMembership(w http.ResponseWriter, r *http.Request) {
	acct := s.account(r.PathValue("org"))
	if acct == nil || acct.Type != orgType {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	role := "admin"
	if acct.Member {
		role = "member"
	}

	writeJSON(w, http.StatusOK, map[string]any{"role": role, "state": "active"})
}

func (s *Server) userRepos(w http.ResponseWriter, _ *http.Request) {
	acct := s.account(s.cfg.User)
	if acct == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}

	s.listRepos(w, acct)
}

func (s *Server) orgInstallations(w http.ResponseWriter, r *http.Request) {
	org := r.PathValue("org")

	s.mu.Lock()

	var out []map[string]any

	for _, in := range s.installations {
		if strings.EqualFold(in.Account, org) {
			j := installationJSON(in, orgType)
			if a := s.apps[in.AppID]; a != nil {
				j["app_slug"], j["client_id"] = a.Slug, a.ClientID
			}

			out = append(out, j)
		}
	}
	s.mu.Unlock()

	slices.SortFunc(out, func(a, b map[string]any) int { return int(a["id"].(int64) - b["id"].(int64)) }) //nolint:forcetypeassert // Set above.
	writeJSON(w, http.StatusOK, map[string]any{keyTotalCount: len(out), "installations": out})
}

func repoPath(r *http.Request) string { return r.PathValue("owner") + "/" + r.PathValue("repo") }

// knownRepo answers 404 for a repository the accounts don't have.
func (s *Server) knownRepo(w http.ResponseWriter, r *http.Request) bool {
	if _, repo := s.repoOf(repoPath(r)); repo == nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return false
	}

	return true
}

func (s *Server) getRepoSecret(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	_, ok := s.repoSecrets[strings.ToLower(repoPath(r))][r.PathValue(keyName)]
	s.mu.Unlock()

	if !s.knownRepo(w, r) {
		return
	}

	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{keyName: r.PathValue(keyName)})
}

type secretBody struct {
	EncryptedValue        string  `json:"encrypted_value"`
	KeyID                 string  `json:"key_id"`
	Visibility            string  `json:"visibility"`
	SelectedRepositoryIDs []int64 `json:"selected_repository_ids"`
}

// decodeSecret reads a secret's value, sealed to the public key the fake
// gives, as GitHub's encrypted_value is.
func (s *Server) decodeSecret(w http.ResponseWriter, r *http.Request) (secretBody, string, bool) {
	var body secretBody
	if !decode(w, r, &body) {
		return body, "", false
	}

	if body.KeyID != secretsKeyID {
		writeError(w, http.StatusUnprocessableEntity, "key_id isn't the public key's")
		return body, "", false
	}

	sealed, err := base64.StdEncoding.DecodeString(body.EncryptedValue)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "encrypted_value isn't base64")
		return body, "", false
	}

	value, ok := box.OpenAnonymous(nil, sealed, s.secretsPub, s.secretsPriv)
	if !ok {
		writeError(w, http.StatusUnprocessableEntity, "encrypted_value isn't sealed to the public key")
		return body, "", false
	}

	return body, string(value), true
}

func (s *Server) putRepoSecret(w http.ResponseWriter, r *http.Request) {
	if !s.knownRepo(w, r) {
		return
	}

	_, value, ok := s.decodeSecret(w, r)
	if !ok {
		return
	}

	s.SetRepoSecret(repoPath(r), r.PathValue(keyName), value)
	notef(w, "secret %s of %s set", r.PathValue(keyName), repoPath(r))
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) deleteRepoSecret(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	m := s.repoSecrets[strings.ToLower(repoPath(r))]
	_, ok := m[r.PathValue(keyName)]
	delete(m, r.PathValue(keyName))
	s.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRepoVars(w http.ResponseWriter, r *http.Request) {
	if !s.knownRepo(w, r) {
		return
	}

	s.mu.Lock()

	vars := make([]map[string]any, 0)
	for name, v := range s.repoVars[strings.ToLower(repoPath(r))] {
		vars = append(vars, map[string]any{keyName: name, keyValue: v})
	}
	s.mu.Unlock()

	slices.SortFunc(vars, byName)
	writeJSON(w, http.StatusOK, map[string]any{keyTotalCount: len(vars), kindVariables: vars})
}

func byName(a, b map[string]any) int {
	return strings.Compare(a[keyName].(string), b[keyName].(string)) //nolint:forcetypeassert // Set by the caller.
}

func (s *Server) getRepoVar(w http.ResponseWriter, r *http.Request) {
	v, ok := s.RepoVariable(repoPath(r), r.PathValue(keyName))
	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{keyName: r.PathValue(keyName), keyValue: v})
}

type varBody struct {
	Name                  string  `json:"name"`
	Value                 *string `json:"value"`
	Visibility            string  `json:"visibility"`
	SelectedRepositoryIDs []int64 `json:"selected_repository_ids"`
}

func (s *Server) createRepoVar(w http.ResponseWriter, r *http.Request) {
	if !s.knownRepo(w, r) {
		return
	}

	var body varBody
	if !decode(w, r, &body) {
		return
	}

	if body.Name == "" || body.Value == nil {
		writeError(w, http.StatusUnprocessableEntity, "name and value are required")
		return
	}

	if _, ok := s.RepoVariable(repoPath(r), body.Name); ok {
		writeError(w, http.StatusConflict, "Already exists - Variable already exists")
		return
	}

	s.SetRepoVariable(repoPath(r), body.Name, *body.Value)
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateRepoVar(w http.ResponseWriter, r *http.Request) {
	var body varBody
	if !decode(w, r, &body) {
		return
	}

	if _, ok := s.RepoVariable(repoPath(r), r.PathValue(keyName)); !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	if body.Value != nil {
		s.SetRepoVariable(repoPath(r), r.PathValue(keyName), *body.Value)
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteRepoVar(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	m := s.repoVars[strings.ToLower(repoPath(r))]
	_, ok := m[r.PathValue(keyName)]
	delete(m, r.PathValue(keyName))
	s.mu.Unlock()

	if !ok {
		writeError(w, http.StatusNotFound, "Not Found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// orgItems must be called with mu held.
func (s *Server) orgItems(kind, org string) map[string]*OrgItem {
	all := s.orgSecrets
	if kind == kindVariables {
		all = s.orgVars
	}

	org = strings.ToLower(org)
	if all[org] == nil {
		all[org] = map[string]*OrgItem{}
	}

	return all[org]
}

func (s *Server) knownOrg(w http.ResponseWriter, r *http.Request) bool {
	if acct := s.account(r.PathValue("org")); acct == nil || acct.Type != orgType {
		writeError(w, http.StatusNotFound, "Not Found")
		return false
	}

	return true
}

func (s *Server) getOrgItem(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.knownOrg(w, r) {
			return
		}

		s.mu.Lock()
		item := s.orgItems(kind, r.PathValue("org"))[r.PathValue(keyName)]

		var resp map[string]any
		if item != nil {
			resp = map[string]any{keyName: r.PathValue(keyName), keyVisibility: item.Visibility}
			if kind == kindVariables {
				resp[keyValue] = item.Value
			}
		}
		s.mu.Unlock()

		if item == nil {
			writeError(w, http.StatusNotFound, "Not Found")
			return
		}

		writeJSON(w, http.StatusOK, resp)
	}
}

func (s *Server) deleteOrgItem(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		items := s.orgItems(kind, r.PathValue("org"))
		_, ok := items[r.PathValue(keyName)]
		delete(items, r.PathValue(keyName))
		s.mu.Unlock()

		if !ok {
			writeError(w, http.StatusNotFound, "Not Found")
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) orgItemRepos(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		acct := s.account(r.PathValue("org"))

		s.mu.Lock()
		item := s.orgItems(kind, r.PathValue("org"))[r.PathValue(keyName)]

		var ids []int64
		if item != nil {
			ids = slices.Clone(item.Repos)
		}
		s.mu.Unlock()

		if item == nil || acct == nil {
			writeError(w, http.StatusNotFound, "Not Found")
			return
		}

		repos := make([]map[string]any, 0, len(ids))

		for i := range acct.Repos {
			if slices.Contains(ids, acct.Repos[i].ID) {
				repos = append(repos, repoJSON(acct, &acct.Repos[i]))
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{keyTotalCount: len(repos), "repositories": repos})
	}
}

func (s *Server) setOrgItemRepos(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SelectedRepositoryIDs []int64 `json:"selected_repository_ids"`
		}

		if !decode(w, r, &body) {
			return
		}

		s.mu.Lock()
		item := s.orgItems(kind, r.PathValue("org"))[r.PathValue(keyName)]

		ok := item != nil && item.Visibility == visSelected
		if ok {
			item.Repos = slices.Clone(body.SelectedRepositoryIDs)
		}
		s.mu.Unlock()

		if !ok {
			writeError(w, http.StatusConflict, "visibility must be selected")
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) changeOrgItemRepo(kind string, add bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}

		s.mu.Lock()
		item := s.orgItems(kind, r.PathValue("org"))[r.PathValue(keyName)]

		status := http.StatusNoContent

		switch {
		case item == nil:
			status = http.StatusNotFound
		case item.Visibility != visSelected:
			status = http.StatusConflict
		case add && !slices.Contains(item.Repos, id):
			item.Repos = append(item.Repos, id)
		case !add:
			item.Repos = slices.DeleteFunc(item.Repos, func(x int64) bool { return x == id })
		}
		s.mu.Unlock()

		if status != http.StatusNoContent {
			writeError(w, status, http.StatusText(status))
			return
		}

		w.WriteHeader(status)
	}
}

func (s *Server) putOrgSecret(w http.ResponseWriter, r *http.Request) {
	if !s.knownOrg(w, r) {
		return
	}

	body, value, ok := s.decodeSecret(w, r)
	if !ok {
		return
	}

	if body.Visibility == "" {
		writeError(w, http.StatusUnprocessableEntity, "visibility is required")
		return
	}

	s.mu.Lock()
	items := s.orgItems("secrets", r.PathValue("org"))
	item := &OrgItem{Value: value, Visibility: body.Visibility}

	// GitHub takes a selected secret set without selected_repository_ids
	// as visible to none, whatever it was visible to before.
	item.Repos = slices.Clone(body.SelectedRepositoryIDs)

	if item.Visibility != visSelected {
		item.Repos = nil
	}

	items[r.PathValue(keyName)] = item
	s.mu.Unlock()

	notef(w, "secret %s of %s set, visibility %s", r.PathValue(keyName), r.PathValue("org"), body.Visibility)
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) listOrgVars(w http.ResponseWriter, r *http.Request) {
	if !s.knownOrg(w, r) {
		return
	}

	s.mu.Lock()

	vars := make([]map[string]any, 0)
	for name, v := range s.orgItems(kindVariables, r.PathValue("org")) {
		vars = append(vars, map[string]any{keyName: name, keyValue: v.Value, keyVisibility: v.Visibility})
	}
	s.mu.Unlock()

	slices.SortFunc(vars, byName)
	writeJSON(w, http.StatusOK, map[string]any{keyTotalCount: len(vars), kindVariables: vars})
}

func (s *Server) writeOrgVar(create bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.knownOrg(w, r) {
			return
		}

		var body varBody
		if !decode(w, r, &body) {
			return
		}

		name := r.PathValue(keyName)
		if create {
			name = body.Name
		}

		s.mu.Lock()
		items := s.orgItems(kindVariables, r.PathValue("org"))
		old := items[name]

		status := http.StatusNoContent

		switch {
		case create && old != nil:
			status = http.StatusConflict
		case create && (name == "" || body.Value == nil || body.Visibility == ""):
			status = http.StatusUnprocessableEntity
		case !create && old == nil:
			status = http.StatusNotFound
		case create:
			items[name] = &OrgItem{Value: *body.Value, Visibility: body.Visibility, Repos: slices.Clone(body.SelectedRepositoryIDs)}
			status = http.StatusCreated
		default:
			if body.Value != nil {
				old.Value = *body.Value
			}

			if body.Visibility != "" {
				old.Visibility = body.Visibility
			}

			if body.SelectedRepositoryIDs != nil {
				old.Repos = slices.Clone(body.SelectedRepositoryIDs)
			}

			if old.Visibility != visSelected {
				old.Repos = nil
			}
		}
		s.mu.Unlock()

		if status >= http.StatusBadRequest {
			writeError(w, status, http.StatusText(status))
			return
		}

		w.WriteHeader(status)
	}
}

// Install installs app appID on account, on all its repositories or on the
// selected ones, as the operator does in the browser, and returns the
// installation's id.
func (s *Server) Install(appID int64, account, selection string, repos ...string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextInstallation++
	s.installations[s.nextInstallation] = &Installation{
		ID: s.nextInstallation, AppID: appID, Account: account, Selection: selection, Repos: slices.Clone(repos),
	}

	return s.nextInstallation
}

// Uninstall removes app appID's installations, as its settings page does.
func (s *Server) Uninstall(appID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	maps.DeleteFunc(s.installations, func(_ int64, in *Installation) bool { return in.AppID == appID })
}

// Installations returns copies of the installations, in order of id.
func (s *Server) Installations() []Installation {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]Installation, 0, len(s.installations))
	for _, in := range s.installations {
		c := *in
		c.Repos = slices.Clone(in.Repos)
		out = append(out, c)
	}

	slices.SortFunc(out, func(a, b Installation) int { return int(a.ID - b.ID) })

	return out
}

// AddAppKey adds a key to app appID, as generating one on its settings
// page does.
func (s *Server) AddAppKey(appID int64, key *rsa.PublicKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.apps[appID].Keys = append(s.apps[appID].Keys, key)
}

// DeleteApp deletes app appID, as its Advanced settings page does, with
// its installations.
func (s *Server) DeleteApp(appID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.apps[appID].deleted = true

	for id, in := range s.installations {
		if in.AppID == appID {
			delete(s.installations, id)
		}
	}
}

// RepoSecret is a repository's secret's value.
func (s *Server) RepoSecret(repo, name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.repoSecrets[strings.ToLower(repo)][name]

	return v, ok
}

// SetRepoSecret sets a repository's secret.
func (s *Server) SetRepoSecret(repo, name, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	repo = strings.ToLower(repo)
	if s.repoSecrets[repo] == nil {
		s.repoSecrets[repo] = map[string]string{}
	}

	s.repoSecrets[repo][name] = value
}

// RepoVariable is a repository's variable's value.
func (s *Server) RepoVariable(repo, name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	v, ok := s.repoVars[strings.ToLower(repo)][name]

	return v, ok
}

// RepoVariables are a repository's variables, by name.
func (s *Server) RepoVariables(repo string) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := map[string]string{}
	maps.Copy(out, s.repoVars[strings.ToLower(repo)])

	return out
}

// SetRepoVariable sets a repository's variable.
func (s *Server) SetRepoVariable(repo, name, value string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	repo = strings.ToLower(repo)
	if s.repoVars[repo] == nil {
		s.repoVars[repo] = map[string]string{}
	}

	s.repoVars[repo][name] = value
}

// OrgSecret is an organization's secret.
func (s *Server) OrgSecret(org, name string) (OrgItem, bool) {
	return s.orgItem("secrets", org, name)
}

// OrgVariable is an organization's variable.
func (s *Server) OrgVariable(org, name string) (OrgItem, bool) {
	return s.orgItem(kindVariables, org, name)
}

func (s *Server) orgItem(kind, org, name string) (OrgItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item := s.orgItems(kind, org)[name]
	if item == nil {
		return OrgItem{}, false
	}

	c := *item
	c.Repos = slices.Clone(item.Repos)

	return c, true
}

// SetOrgSecret sets an organization's secret.
func (s *Server) SetOrgSecret(org, name string, item OrgItem) {
	s.setOrgItem("secrets", org, name, item)
}

// SetOrgVariable sets an organization's variable.
func (s *Server) SetOrgVariable(org, name string, item OrgItem) {
	s.setOrgItem(kindVariables, org, name, item)
}

func (s *Server) setOrgItem(kind, org, name string, item OrgItem) {
	s.mu.Lock()
	defer s.mu.Unlock()

	item.Repos = slices.Clone(item.Repos)
	s.orgItems(kind, org)[name] = &item
}

// String describes an installation, for test failures.
func (in Installation) String() string {
	return fmt.Sprintf("installation %d of app %d on %s, %s %v", in.ID, in.AppID, in.Account, in.Selection, in.Repos)
}

// pathID is the path's numeric id, or answers 404, as GitHub does for a
// path whose id isn't a number.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not Found")
		return 0, false
	}

	return id, true
}

// State is a copy of what the `github app` commands change on GitHub.
type State struct {
	// DeletedApps are the ids of the apps deleted, in order.
	DeletedApps   []int64
	Installations []Installation
	// RepoSecrets and RepoVars are by repository, then name.
	RepoSecrets map[string]map[string]string
	RepoVars    map[string]map[string]string
	// OrgSecrets and OrgVars are by organization, then name, each with
	// its selected repositories in order.
	OrgSecrets map[string]map[string]OrgItem
	OrgVars    map[string]map[string]OrgItem
}

// State is a copy of the apps' state, the installations and the Actions
// secrets and variables.
func (s *Server) State() State {
	inst := s.Installations()

	s.mu.Lock()
	defer s.mu.Unlock()

	st := State{
		Installations: inst,
		RepoSecrets:   copyNested(s.repoSecrets, func(v string) string { return v }),
		RepoVars:      copyNested(s.repoVars, func(v string) string { return v }),
		OrgSecrets:    copyNested(s.orgSecrets, copyOrgItem),
		OrgVars:       copyNested(s.orgVars, copyOrgItem),
	}

	for _, id := range slices.Sorted(maps.Keys(s.apps)) {
		if s.apps[id].deleted {
			st.DeletedApps = append(st.DeletedApps, id)
		}
	}

	return st
}

func copyOrgItem(item *OrgItem) OrgItem {
	c := *item
	c.Repos = slices.Sorted(slices.Values(item.Repos))

	return c
}

// copyNested copies m, leaving out its empty inner maps.
func copyNested[V, W any](m map[string]map[string]V, f func(V) W) map[string]map[string]W {
	out := map[string]map[string]W{}

	for k, inner := range m {
		if len(inner) == 0 {
			continue
		}

		out[k] = map[string]W{}
		for name, v := range inner {
			out[k][name] = f(v)
		}
	}

	return out
}

// Lines are the state one item a line, in order, for comparing states and
// showing how they differ; values are shown by length and a hash, so a key
// in a secret isn't shown.
func (st State) Lines() []string {
	var out []string

	for _, id := range st.DeletedApps {
		out = append(out, fmt.Sprintf("app %d deleted", id))
	}

	for _, in := range st.Installations {
		out = append(out, in.String())
	}

	add := func(kind string, m map[string]map[string]string) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			for _, name := range slices.Sorted(maps.Keys(m[k])) {
				out = append(out, fmt.Sprintf("%s %s %s = %s", kind, k, name, digest(m[k][name])))
			}
		}
	}

	addOrg := func(kind string, m map[string]map[string]OrgItem) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			for _, name := range slices.Sorted(maps.Keys(m[k])) {
				it := m[k][name]
				out = append(out, fmt.Sprintf("%s %s %s = %s, %s %v", kind, k, name, digest(it.Value), it.Visibility, it.Repos))
			}
		}
	}

	add("repository secret", st.RepoSecrets)
	add("repository variable", st.RepoVars)
	addOrg("organization secret", st.OrgSecrets)
	addOrg("organization variable", st.OrgVars)

	return out
}

// digest is v when it is short and on one line, and otherwise its length
// and the start of its SHA-256.
func digest(v string) string {
	if len(v) <= 64 && !strings.ContainsAny(v, "\n") {
		return strconv.Quote(v)
	}

	sum := sha256.Sum256([]byte(v))

	return fmt.Sprintf("(%d bytes, sha256 %x)", len(v), sum[:6])
}

// SeenBy are the Actions secrets and variables a workflow in repo sees, by
// name: the repository's own, and its organization's that are visible to
// it, the repository's own winning where both have one.
func (s *Server) SeenBy(repo string) (secrets, vars map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := func(own map[string]string, org map[string]*OrgItem) map[string]string {
		out := map[string]string{}

		// On GitHub Free, an organization's secrets and variables reach
		// public repositories only.
		acct, r := s.repoOf(repo)
		if acct != nil && r != nil && acct.Type == orgType && (acct.Plan != "free" || r.Visibility == "public") {
			for name, it := range org {
				if visibleTo(it, r) {
					out[name] = it.Value
				}
			}
		}

		maps.Copy(out, own)

		return out
	}

	owner, _, _ := strings.Cut(repo, "/")
	repo = strings.ToLower(repo)

	return seen(s.repoSecrets[repo], s.orgSecrets[strings.ToLower(owner)]),
		seen(s.repoVars[repo], s.orgVars[strings.ToLower(owner)])
}

func visibleTo(it *OrgItem, r *Repo) bool {
	switch it.Visibility {
	case selectionAll:
		return true
	case "private":
		return r.Visibility != "public"
	case visSelected:
		return slices.Contains(it.Repos, r.ID)
	default:
		return false
	}
}

// DeleteRepoVariable deletes a repository's variable.
func (s *Server) DeleteRepoVariable(repo, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.repoVars[strings.ToLower(repo)], name)
}

// DeleteOrgVariable deletes an organization's variable.
func (s *Server) DeleteOrgVariable(org, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.orgItems(kindVariables, org), name)
}

// AppKeys are the public halves of app appID's keys, those GitHub accepts
// its JWTs signed with; none for an app it doesn't know or that was
// deleted.
func (s *Server) AppKeys(appID int64) []*rsa.PublicKey {
	s.mu.Lock()
	defer s.mu.Unlock()

	if a := s.apps[appID]; a != nil && !a.deleted {
		return slices.Clone(a.Keys)
	}

	return nil
}

// DeleteOrgSecret removes an organization secret, as the settings page does.
func (s *Server) DeleteOrgSecret(org, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.orgItems("secrets", org), name)
}

// DeleteRepoSecret removes a repository's secret, as the settings page does.
func (s *Server) DeleteRepoSecret(repo, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.repoSecrets[strings.ToLower(repo)], name)
}
