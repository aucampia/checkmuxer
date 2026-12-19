package cli

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// The app's Actions variables and secret, as I9 and I13 name them.
const (
	varID          = "CHECKMUXER_APP_ID"
	varClientID    = "CHECKMUXER_APP_CLIENT_ID"
	varSlug        = "CHECKMUXER_APP_SLUG"
	varFingerprint = "CHECKMUXER_APP_KEY_FINGERPRINT"
	secretKey      = "CHECKMUXER_APP_PRIVATE_KEY" //nolint:gosec // The secret's name, not its value.
)

var appVars = []string{varID, varClientID, varSlug, varFingerprint}

const (
	ghTypeOrganization = "Organization"
	visibilitySelected = "selected"
	visibilityAll      = "all"
	planFree           = "free"
	visibilityPrivate  = "private"
	visibilityPublic   = "public"
	methodFlag         = "--method"
)

// repoInfo is what GET /repos/OWNER/NAME gives.
type repoInfo struct {
	ID         int64  `json:"id"`
	FullName   string `json:"full_name"`
	Private    bool   `json:"private"`
	Visibility string `json:"visibility"`
	Archived   bool   `json:"archived"`
	Owner      struct {
		Login string `json:"login"`
		Type  string `json:"type"`
		ID    int64  `json:"id"`
	} `json:"owner"`
	Permissions struct {
		Admin bool `json:"admin"`
	} `json:"permissions"`
}

func (r repoInfo) ownerName() string { return r.Owner.Login }

func (r repoInfo) ownerIsOrg() bool { return r.Owner.Type == ghTypeOrganization }

// splitRepo is OWNER and NAME of OWNER/NAME.
func splitRepo(full string) (string, string) {
	owner, name, _ := strings.Cut(full, "/")

	return owner, name
}

// repo reads a repository, and stops when it can't be set up: it doesn't
// exist, is archived, or gh's user isn't an admin of it.
func (s *appSession) repo(full string) (repoInfo, error) {
	var r repoInfo

	if err := s.gh.api(s.ctx, "repos/"+full, &r); err != nil {
		if isNotFound(err) {
			return r, fmt.Errorf("%s doesn't exist, or %s can't see it", full, s.login)
		}

		return r, err
	}

	switch {
	case r.Archived:
		return r, fmt.Errorf("%s is archived, so its secrets and variables can't be set", full)
	case !r.Permissions.Admin:
		return r, fmt.Errorf("%s isn't an admin of %s, so its secrets and variables can't be set", s.login, full)
	}

	return r, nil
}

// ghAccount is a user or organization, from GET /users/NAME.
type ghAccount struct {
	// Type is "User" or "Organization".
	Type string `json:"type"`
	ID   int64  `json:"id"`
}

func (s *appSession) account(name string) (ghAccount, error) {
	var acct ghAccount

	if err := s.gh.api(s.ctx, "users/"+name, &acct); err != nil {
		if isNotFound(err) {
			return acct, fmt.Errorf("there is no account %s on %s", name, s.host)
		}

		return acct, err
	}

	return acct, nil
}

// orgFree says whether org is on GitHub Free, as GET /orgs/ORG's plan.name
// says; one that can't be read is taken as Free, the safe side, with a
// warning. A rate limit is returned, since it stops the command.
func (s *appSession) orgFree(org string) (bool, error) {
	var o struct {
		Plan *struct {
			Name string `json:"name"`
		} `json:"plan"`
	}

	err := s.gh.api(s.ctx, "orgs/"+org, &o)
	if isRateLimit(err) {
		return false, err
	}

	if err != nil || o.Plan == nil {
		s.warnf("can't read %s's plan, which needs an owner of it; taking it as GitHub Free", org)

		return true, nil //nolint:nilerr // Taken as Free, the safe side.
	}

	return o.Plan.Name == planFree, nil
}

// variables reads the Actions variables of a repository, OWNER/NAME, or of
// an organization, ORG, by name.
func (s *appSession) variables(target string) (map[string]string, error) {
	path := "repos/" + target + "/actions/variables?per_page=30"
	if !strings.Contains(target, "/") {
		path = "orgs/" + target + "/actions/variables?per_page=30"
	}

	if vars, ok := s.varCache[target]; ok {
		return vars, nil
	}

	vars := map[string]string{}

	err := s.gh.apiPages(s.ctx, path, func(page json.RawMessage) error {
		var p struct {
			Variables []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"variables"`
		}

		if err := json.Unmarshal(page, &p); err != nil {
			return fmt.Errorf("reading %s's variables: %w", target, err)
		}

		for _, v := range p.Variables {
			vars[v.Name] = v.Value
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	if s.varCache == nil {
		s.varCache = map[string]map[string]string{}
	}

	s.varCache[target] = vars

	return vars, nil
}

// hasSecret says whether a repository, OWNER/NAME, or an organization has
// the app's secret, reading its name alone.
func (s *appSession) hasSecret(target string) (bool, error) {
	path := "repos/" + target + "/actions/secrets/" + secretKey
	if !strings.Contains(target, "/") {
		path = "orgs/" + target + "/actions/secrets/" + secretKey
	}

	err := s.gh.api(s.ctx, path, nil)
	if isNotFound(err) {
		return false, nil
	}

	return err == nil, err
}

// orgSecretInfo is the organization's app secret.
type orgSecretInfo struct {
	Visibility string `json:"visibility"`
}

// orgSecret reads the organization's secret, nil when it isn't set.
func (s *appSession) orgSecret(org string) (*orgSecretInfo, error) {
	var sec orgSecretInfo

	err := s.gh.api(s.ctx, "orgs/"+org+"/actions/secrets/"+secretKey, &sec)
	if isNotFound(err) {
		return nil, nil
	}

	if err != nil {
		return nil, orgCallError(err, "reading "+org+"'s secrets")
	}

	return &sec, nil
}

// orgSelectedRepos lists the ids of the repositories an organization
// secret, or with variable set a variable, is visible to.
func (s *appSession) orgSelectedRepos(org, kind, name string) ([]int64, error) {
	var ids []int64

	err := s.gh.apiPages(s.ctx, "orgs/"+org+"/actions/"+kind+"/"+name+"/repositories?per_page=100", func(page json.RawMessage) error {
		var p struct {
			Repositories []struct {
				ID int64 `json:"id"`
			} `json:"repositories"`
		}

		if err := json.Unmarshal(page, &p); err != nil {
			return err
		}

		for _, r := range p.Repositories {
			ids = append(ids, r.ID)
		}

		return nil
	})

	return ids, err
}

// orgInstallation is one of GET /orgs/ORG/installations.
type orgInstallation struct {
	ID                  int64  `json:"id"`
	AppID               int64  `json:"app_id"`
	AppSlug             string `json:"app_slug"`
	ClientID            string `json:"client_id"`
	RepositorySelection string `json:"repository_selection"`
}

// orgInstallations lists an organization's app installations.
func (s *appSession) orgInstallations(org string) ([]orgInstallation, error) {
	var all []orgInstallation

	err := s.gh.apiPages(s.ctx, "orgs/"+org+"/installations?per_page=100", func(page json.RawMessage) error {
		var p struct {
			Installations []orgInstallation `json:"installations"`
		}

		if err := json.Unmarshal(page, &p); err != nil {
			return err
		}

		all = append(all, p.Installations...)

		return nil
	})

	return all, orgCallError(err, "listing "+org+"'s installations")
}

// ownerRepos lists the repositories of owner, an organization or gh's own
// user.
func (s *appSession) ownerRepos(owner string, isOrg bool) ([]repoInfo, error) {
	path := "orgs/" + owner + "/repos?per_page=100&type=all"
	if !isOrg {
		if !strings.EqualFold(owner, s.login) {
			return nil, fmt.Errorf("%s's repositories can only be listed by %s, not by %s", owner, owner, s.login)
		}

		path = "user/repos?per_page=100&affiliation=owner"
	}

	var repos []repoInfo

	err := s.gh.apiPages(s.ctx, path, func(page json.RawMessage) error {
		var p []repoInfo
		if err := json.Unmarshal(page, &p); err != nil {
			return err
		}

		repos = append(repos, p...)

		return nil
	})

	return repos, err
}

// holderScan is what GitHub's variables say about who holds the app's
// keys, as B21 says: the organization's and each repository's variables.
type holderScan struct {
	owner string
	isOrg bool
	// vars are the app's variables by holder, an organization or
	// OWNER/NAME, for those that have any.
	vars map[string]map[string]string
	// unreadable lists the holders whose variables can't be read, which
	// count as possible holders.
	unreadable []string
}

// scanHolders reads the variables of owner, when an organization, and of
// each of its repositories, one call at a time. Those whose variables name
// another app than app are left out, so another app's credentials are
// never taken for app's.
func (s *appSession) scanHolders(app *ghapp.App, owner string, isOrg bool) (*holderScan, error) {
	scan := &holderScan{owner: owner, isOrg: isOrg, vars: map[string]map[string]string{}}

	if isOrg {
		vars, err := s.variables(owner)
		if err != nil {
			if isRateLimit(err) {
				return nil, err
			}

			if needsAdminOrg(err) {
				return nil, adminOrgError("reading " + owner + "'s variables")
			}

			scan.unreadable = append(scan.unreadable, owner)
		} else if own := appOnly(vars); len(own) > 0 && s.namesApp(owner, own, app) {
			scan.vars[owner] = own
		}
	}

	repos, err := s.ownerRepos(owner, isOrg)
	if err != nil {
		return nil, err
	}

	listed := map[string]bool{}
	names := make([]string, 0, len(repos))

	for _, r := range repos {
		listed[strings.ToLower(r.FullName)] = true
		names = append(names, r.FullName)
	}

	recorded := map[string]bool{}

	// A repository the record names as a holder may be missing from the
	// listing, so it is read too; a 404 means it is gone.
	for _, k := range app.Keys {
		for _, h := range k.Holders {
			if l := strings.ToLower(h); strings.Contains(h, "/") && strings.EqualFold(ownerOf(h), owner) && !listed[l] && !recorded[l] {
				recorded[l] = true
				names = append(names, h)
			}
		}
	}

	for _, name := range names {
		vars, err := s.variables(name)
		if err != nil {
			if isRateLimit(err) {
				return nil, err
			}

			if isNotFound(err) && recorded[strings.ToLower(name)] {
				s.trace(name + " isn't there; left out")

				continue
			}

			scan.unreadable = append(scan.unreadable, name)

			continue
		}

		if own := appOnly(vars); len(own) > 0 && s.namesApp(name, own, app) {
			scan.vars[name] = own
		}
	}

	return scan, nil
}

func ownerOf(full string) string {
	owner, _ := splitRepo(full)

	return owner
}

// namesApp says whether a holder's variables are app's, or name no app. An
// id or client id of another app rules it out, and so does another slug,
// unless an id or client id says it is app's.
func (s *appSession) namesApp(holder string, vars map[string]string, app *ghapp.App) bool {
	id, clientID, slug := vars[varID], vars[varClientID], vars[varSlug]
	appID := strconv.FormatInt(app.ID, 10)

	other := (id != "" && app.ID != 0 && id != appID) || (clientID != "" && app.ClientID != "" && clientID != app.ClientID)
	confirmed := names(id, appID, app.ID != 0) || names(clientID, app.ClientID, app.ClientID != "")

	if other || (slug != "" && app.Slug != "" && slug != app.Slug && !confirmed) {
		s.trace(fmt.Sprintf("%s's variables name another app (id %s, client id %s, slug %s); left out", holder, orDash(id), orDash(clientID), orDash(slug)))

		return false
	}

	return true
}

func appOnly(vars map[string]string) map[string]string {
	out := map[string]string{}

	for _, n := range appVars {
		if v, ok := vars[n]; ok {
			out[n] = v
		}
	}

	return out
}

// holders lists those whose fingerprint variable names fingerprint, the
// organization first, then repositories by name.
func (h *holderScan) holders(fingerprint string) []string {
	var out []string

	for holder, vars := range h.vars {
		if vars[varFingerprint] == fingerprint {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// appHolders lists those whose variables name the app, by its id, client
// id or slug, or a fingerprint in fingerprints. The scan has left out
// those that name another app.
func (h *holderScan) appHolders(app *ghapp.App, fingerprints []string) []string {
	var out []string

	for holder, vars := range h.vars {
		if names(vars[varID], strconv.FormatInt(app.ID, 10), app.ID != 0) || names(vars[varClientID], app.ClientID, app.ClientID != "") ||
			names(vars[varSlug], app.Slug, app.Slug != "") || slices.Contains(fingerprints, vars[varFingerprint]) {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// fingerprints lists every fingerprint the variables name.
func (h *holderScan) fingerprints() []string {
	var out []string

	for _, vars := range h.vars {
		if fp := vars[varFingerprint]; fp != "" && !slices.Contains(out, fp) {
			out = append(out, fp)
		}
	}

	slices.Sort(out)

	return out
}

// holderOrder puts an organization before repositories.
func holderOrder(a, b string) int {
	ar, br := strings.Contains(a, "/"), strings.Contains(b, "/")
	if ar != br {
		if br {
			return -1
		}

		return 1
	}

	return strings.Compare(a, b)
}

func isRateLimit(err error) bool {
	rl, _ := asRateLimit(err)

	return rl != nil
}

// URLs of GitHub's pages.

func (s *appSession) appSettingsURL(app *ghapp.App, page string) string {
	base := s.server + "/settings/apps/" + url.PathEscape(app.Slug)
	if app.OwnerType == ghapp.OwnerOrganization {
		base = s.server + "/organizations/" + url.PathEscape(app.Owner) + "/settings/apps/" + url.PathEscape(app.Slug)
	}

	if page != "" {
		base += "/" + page
	}

	return base
}

// installURL is the app's install page, with the owner and, when repoID
// isn't 0, the one repository picked, or all of them when it is.
func (s *appSession) installURL(app *ghapp.App, ownerID, repoID int64) string {
	u := s.server + "/apps/" + url.PathEscape(app.Slug) + "/installations/new"
	if ownerID == 0 {
		return u
	}

	q := "?suggested_target_id=" + strconv.FormatInt(ownerID, 10)
	if repoID != 0 {
		q += "&repository_ids[]=" + strconv.FormatInt(repoID, 10)
	}

	return u + "/permissions" + q
}

func (s *appSession) installationURL(app *ghapp.App, id int64) string {
	base := s.server + "/settings/installations"
	if app.OwnerType == ghapp.OwnerOrganization {
		base = s.server + "/organizations/" + url.PathEscape(app.Owner) + "/settings/installations"
	}

	if id != 0 {
		base += "/" + strconv.FormatInt(id, 10)
	}

	return base
}

// names says whether a variable's value is want, when want is known.
func names(value, want string, known bool) bool {
	return known && value != "" && value == want
}
