package cli

import (
	"fmt"
	"net/url"
	"slices"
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
// warning.
func (s *appSession) orgFree(org string) bool {
	client, err := s.client()
	if err != nil {
		s.warnf("can't read %s's plan, so taking it as GitHub Free: %v", org, err)

		return true
	}

	o, _, err := client.Organizations.Get(s.ctx, org)
	if err != nil {
		s.warnf("can't read %s's plan, so taking it as GitHub Free: %v", org, s.callError(err))

		return true
	}

	if o.Plan == nil {
		s.warnf("can't read %s's plan, which needs an owner of it; taking it as GitHub Free", org)

		return true
	}

	return o.Plan.GetName() == planFree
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

// holderScan is what GitHub's variables say about who holds the app's
// keys, as B21 says: the organization's and each repository's variables.
type holderScan struct {
	owner string
	isOrg bool
	// vars are the app's variables by holder, an organization or
	// OWNER/NAME, for those that have any.
	vars map[string]map[string]string
	// unreadable lists the holders whose variables can't be read, which
	// count as possible holders, and why, by holder.
	unreadable []string
	why        map[string]error
	// secretOnly are, in lower case, the holders the App record names that
	// have the app's secret and no variable saying which key it holds.
	secretOnly map[string]bool
}

func (h *holderScan) cantRead(holder string, err error) {
	h.unreadable = append(h.unreadable, holder)
	h.why[holder] = err
}

// reasons names holders, which are unreadable, each with why.
func (h *holderScan) reasons(holders []string) string {
	named := make([]string, 0, len(holders))
	for _, holder := range holders {
		named = append(named, fmt.Sprintf("%s (%v)", holder, h.why[holder]))
	}

	return joinNames(named)
}

// scanHolders reads the variables of owner, when an organization, and of
// each of its repositories, one call at a time. Those whose variables name
// another app than app are left out, so another app's credentials are
// never taken for app's.
func (s *appSession) scanHolders(app *ghapp.App, owner string, isOrg bool) (*holderScan, error) {
	scan := &holderScan{
		owner: owner, isOrg: isOrg, vars: map[string]map[string]string{}, why: map[string]error{},
		secretOnly: map[string]bool{},
	}

	if isOrg {
		switch vars := s.variables(owner); vars.state {
		case unknown, absent:
			if needsAdminOrg(vars.why) {
				return nil, s.adminOrgError("reading " + owner + "'s variables")
			}

			scan.cantRead(owner, vars.why)
		case present:
			if own := appOnly(vars.value); len(own) > 0 && s.namesApp(owner, own, app) {
				scan.vars[owner] = own
			}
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
		switch vars := s.variables(name); vars.state {
		case unknown, absent:
			// The rest would only be refused the same way.
			if limit := s.limits.Err(); limit != nil {
				return nil, limit
			}

			if vars.state == absent && recorded[strings.ToLower(name)] {
				s.trace(name + " isn't there; left out")

				continue
			}

			scan.cantRead(name, vars.why)
		case present:
			if own := appOnly(vars.value); len(own) > 0 && s.namesApp(name, own, app) {
				scan.vars[name] = own
			}
		}
	}

	return scan, s.findSecretOnly(scan, app, owner)
}

// findSecretOnly reads, for each holder the App record names that no
// fingerprint variable speaks for, whether it has the secret, as after
// setting one failed once the variable naming its key was deleted.
func (s *appSession) findSecretOnly(scan *holderScan, app *ghapp.App, owner string) error {
	for _, k := range app.Keys {
		for _, h := range k.Holders {
			if !strings.EqualFold(ownerOf(h), owner) && !strings.EqualFold(h, owner) ||
				scan.secretOnly[strings.ToLower(h)] || slices.ContainsFunc(scan.unreadable, func(u string) bool { return strings.EqualFold(u, h) }) {
				continue
			}

			vars := s.variables(h)
			switch vars.state {
			case unknown, absent:
				// Gone, or counted as unreadable above.
				continue
			case present:
			}

			own := appOnly(vars.value)
			if own[varFingerprint] != "" || len(own) > 0 && !s.namesApp(h, own, app) {
				continue
			}

			switch has := s.hasSecret(h); has.state {
			case present:
				scan.secretOnly[strings.ToLower(h)] = true
			case unknown:
				if limit := s.limits.Err(); limit != nil {
					return limit
				}

				scan.cantRead(h, has.why)
			case absent:
			}
		}
	}

	return nil
}

func ownerOf(full string) string {
	owner, _ := splitRepo(full)

	return owner
}

// namesApp says whether a holder's variables are app's, or name no app, as
// matchIdentity decides.
func (s *appSession) namesApp(holder string, vars map[string]string, app *ghapp.App) bool {
	seen := identityOfVars(vars)
	if matchIdentity(identityOf(app), seen) == identityOther {
		s.trace(fmt.Sprintf("%s's variables name another app (%s); left out", holder, seen))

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
		if matchIdentity(identityOf(app), identityOfVars(vars)) == identitySame || slices.Contains(fingerprints, vars[varFingerprint]) {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// allHolders lists those appHolders and recordedSecretOnly find for the app
// and its recorded keys.
func (h *holderScan) allHolders(app *ghapp.App) []string {
	fps := make([]string, 0, len(app.Keys))
	for _, k := range app.Keys {
		fps = append(fps, k.Fingerprint)
	}

	out := h.appHolders(app, fps)

	// One with the secret and only some of the variables is in both.
	for _, holder := range h.recordedSecretOnly(app) {
		if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, holder) }) {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// recordedSecretOnly lists those in secretOnly, named as vars names them,
// or else as the App record does, which may differ in case.
func (h *holderScan) recordedSecretOnly(app *ghapp.App) []string {
	var out []string

	for _, k := range app.Keys {
		for _, holder := range h.unnamed(app, k.Fingerprint) {
			for listed := range h.vars {
				if strings.EqualFold(listed, holder) {
					holder = listed
				}
			}

			if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, holder) }) {
				out = append(out, holder)
			}
		}
	}

	return out
}

// unnamed lists those the App record says hold fingerprint, which have the
// secret but no variable naming its key.
func (h *holderScan) unnamed(app *ghapp.App, fingerprint string) []string {
	k := app.Key(fingerprint)
	if k == nil {
		return nil
	}

	var out []string

	for _, holder := range k.Holders {
		if h.secretOnly[strings.ToLower(holder)] {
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
