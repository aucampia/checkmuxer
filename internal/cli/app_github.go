package cli

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	gogh "github.com/google/go-github/v94/github"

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
	kindSecrets        = "secrets"
	kindVariables      = "variables"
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

// repoOf is repoInfo of what go-github gives.
func repoOf(r *gogh.Repository) repoInfo {
	info := repoInfo{
		ID: r.GetID(), FullName: r.GetFullName(), Private: r.GetPrivate(), Visibility: r.GetVisibility(), Archived: r.GetArchived(),
	}
	info.Owner.Login, info.Owner.Type, info.Owner.ID = r.GetOwner().GetLogin(), r.GetOwner().GetType(), r.GetOwner().GetID()
	info.Permissions.Admin = r.GetPermissions().GetAdmin()

	return info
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

	client, err := s.client()
	if err != nil {
		return r, err
	}

	owner, name := splitRepo(full)

	got, _, err := client.Repositories.Get(s.ctx, owner, name)
	switch read := readingOf(got, err); read.state {
	case absent:
		return r, fmt.Errorf("%s doesn't exist, or %s can't see it", full, s.login)
	case unknown:
		return r, s.callError(read.why)
	case present:
	}

	r = repoOf(got)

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

	client, err := s.client()
	if err != nil {
		return acct, err
	}

	u, _, err := client.Users.Get(s.ctx, name)
	switch read := readingOf(u, err); read.state {
	case absent:
		return acct, fmt.Errorf("there is no account %s on %s", name, s.host)
	case unknown:
		return acct, s.callError(read.why)
	case present:
	}

	return ghAccount{Type: u.GetType(), ID: u.GetID()}, nil
}

// orgFree says whether org is on GitHub Free, as GET /orgs/ORG's plan.name
// says; one that can't be read is taken as Free, the safe side, with a
// warning. A read the session's end cut short says nothing of the plan, so
// gives the context's error.
func (s *appSession) orgFree(org string) (bool, error) {
	var o *gogh.Organization

	client, err := s.client()
	if err == nil {
		if o, _, err = client.Organizations.Get(s.ctx, org); err != nil {
			err = s.callError(err)
		}
	}

	if ctxErr := s.ctx.Err(); ctxErr != nil {
		return false, ctxErr
	}

	if err != nil {
		s.warnf("can't read %s's plan, so taking it as GitHub Free: %v", org, err)

		return true, nil
	}

	if o.Plan == nil {
		s.warnf("can't read %s's plan, which needs an owner of it; taking it as GitHub Free", org)

		return true, nil
	}

	return o.Plan.GetName() == planFree, nil
}

// variables reads the Actions variables of a repository, OWNER/NAME, or of
// an organization, ORG, by name.
func (s *appSession) variables(target string) reading[map[string]string] {
	// Names on GitHub ignore case.
	cached := strings.ToLower(target)
	if vars, ok := s.varCache[cached]; ok {
		return found(vars)
	}

	client, err := s.client()
	if err != nil {
		return unread[map[string]string](err)
	}

	opts := &gogh.ListOptions{PerPage: 30}

	list := client.Actions.ListOrgVariablesIter(s.ctx, target, opts)
	if owner, name, ok := strings.Cut(target, "/"); ok {
		list = client.Actions.ListRepoVariablesIter(s.ctx, owner, name, opts)
	}

	vars := map[string]string{}

	for v, err := range list {
		if err != nil {
			return failed[map[string]string](s.callError(err))
		}

		vars[v.Name] = v.Value
	}

	if s.varCache == nil {
		s.varCache = map[string]map[string]string{}
	}

	s.varCache[cached] = vars

	return found(vars)
}

// hasSecret says whether a repository, OWNER/NAME, or an organization has
// the app's secret, reading its name alone.
func (s *appSession) hasSecret(target string) reading[struct{}] {
	client, err := s.client()
	if err != nil {
		return unread[struct{}](err)
	}

	if owner, name, ok := strings.Cut(target, "/"); ok {
		_, _, err = client.Actions.GetRepoSecret(s.ctx, owner, name, secretKey)
	} else {
		_, _, err = client.Actions.GetOrgSecret(s.ctx, target, secretKey)
	}

	return readingOf(struct{}{}, s.callError(err))
}

// orgSecretInfo is the organization's app secret.
type orgSecretInfo struct {
	Visibility string `json:"visibility"`
}

// orgSecret reads the organization's secret.
func (s *appSession) orgSecret(org string) reading[orgSecretInfo] {
	client, err := s.client()
	if err != nil {
		return unread[orgSecretInfo](err)
	}

	sec, _, err := client.Actions.GetOrgSecret(s.ctx, org, secretKey)
	if err != nil {
		return failed[orgSecretInfo](s.orgCallError(s.callError(err), "reading "+org+"'s secrets"))
	}

	return found(orgSecretInfo{Visibility: sec.Visibility})
}

// orgSelectedRepos lists the ids of the repositories an organization
// secret, or with variable set a variable, is visible to.
func (s *appSession) orgSelectedRepos(org, kind, name string) reading[[]int64] {
	client, err := s.client()
	if err != nil {
		return unread[[]int64](err)
	}

	opts := &gogh.ListOptions{PerPage: 100}

	list := client.Actions.ListSelectedReposForOrgSecretIter(s.ctx, org, name, opts)
	if kind == kindVariables {
		list = client.Actions.ListSelectedReposForOrgVariableIter(s.ctx, org, name, opts)
	}

	var ids []int64

	for r, err := range list {
		if err != nil {
			return failed[[]int64](s.callError(err))
		}

		ids = append(ids, r.GetID())
	}

	return found(ids)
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
func (s *appSession) orgInstallations(org string) reading[[]orgInstallation] {
	client, err := s.client()
	if err != nil {
		return unread[[]orgInstallation](err)
	}

	var all []orgInstallation

	for in, err := range client.Organizations.ListInstallationsIter(s.ctx, org, &gogh.ListOptions{PerPage: 100}) {
		if err != nil {
			return failed[[]orgInstallation](s.orgCallError(s.callError(err), "listing "+org+"'s installations"))
		}

		all = append(all, orgInstallation{
			ID: in.GetID(), AppID: in.GetAppID(), AppSlug: in.GetAppSlug(), ClientID: in.GetClientID(), RepositorySelection: in.GetRepositorySelection(),
		})
	}

	return found(all)
}

// ownerRepos lists the repositories of owner, an organization or gh's own
// user.
func (s *appSession) ownerRepos(owner string, isOrg bool) ([]repoInfo, error) {
	if !isOrg && !strings.EqualFold(owner, s.login) {
		return nil, fmt.Errorf("%s's repositories can only be listed by %s, not by %s", owner, owner, s.login)
	}

	client, err := s.client()
	if err != nil {
		return nil, err
	}

	page := gogh.ListOptions{PerPage: 100}

	list := client.Repositories.ListByAuthenticatedUserIter(s.ctx, &gogh.RepositoryListByAuthenticatedUserOptions{Affiliation: "owner", ListOptions: page})
	if isOrg {
		list = client.Repositories.ListByOrgIter(s.ctx, owner, &gogh.RepositoryListByOrgOptions{Type: "all", ListOptions: page})
	}

	var repos []repoInfo

	for r, err := range list {
		if err != nil {
			return nil, s.callError(err)
		}

		repos = append(repos, repoOf(r))
	}

	return repos, nil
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
