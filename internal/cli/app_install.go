package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// The key sources, as --key-source names them, and file for --key-file.
const (
	sourceAuto   = "auto"
	sourceRepo   = "repo"
	sourceOrg    = "org"
	sourceRecord = "record"
	sourceNew    = "new"
	sourceFile   = "file"
	// sourceMemory is setup's key, which GitHub just made.
	sourceMemory = "memory"
)

// pollInterval is the shortest wait between polls for the installation,
// as B23 says.
const pollInterval = 5 * time.Second

// GitHubAppInstallCmd is `checkmuxer github app install`.
type GitHubAppInstallCmd struct {
	appFlags    `embed:""`
	targetFlags `embed:""`
	appIDFlags  `embed:""`

	KeySource string `default:"auto"                                                                                                                                                                        enum:"auto,repo,org,record,new" help:"Where the key comes from: auto, the default, the first of repo, org and record that has one; repo, the repository's own secret; org, the organization's; record, the App record's key store; new, a key generated for this repository alone." placeholder:"auto|repo|org|record|new"`
	KeyFile   string `help:"A key to put in the repository's secret, such as one just generated, deleted from disk after."                                                                                  placeholder:"PATH"              type:"path"`
	Force     bool   `help:"Write over the repository's own secret, or the organization's with --org; with --key-source org, delete the repository's own secret and variables so the organization's apply."`
	NoBrowser bool   `help:"Print the install and settings URLs, without opening a browser."`
	Apply     bool   `help:"Do it, rather than only saying what it would do."`
}

// Validate implements kong's validation hook.
func (c *GitHubAppInstallCmd) Validate() error {
	if c.KeyFile != "" && c.KeySource != sourceAuto {
		return errors.New("--key-source and --key-file can't be used together")
	}

	return c.validate()
}

// Run implements the command.
func (c *GitHubAppInstallCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
		tgt, err := s.resolveTarget(c.targetFlags)
		if err != nil {
			return err
		}

		in := installOpts{source: c.KeySource, keyFile: c.KeyFile, force: c.Force, ids: c.appIDFlags}
		if in.source == "" {
			in.source = sourceAuto
		}

		if tgt.org != "" {
			return s.installOrg(tgt.org, in)
		}

		return s.installRepo(tgt.repo, in)
	})
}

// installOpts are what install is asked to do.
type installOpts struct {
	source  string
	keyFile string
	force   bool
	ids     appIDFlags
	// key is setup's key, held in memory.
	key *ghapp.Key
	// app is setup's app, just registered.
	app *ghapp.App
	rec *ghapp.RecordFile
}

// repoPlan is what install decided for one repository.
type repoPlan struct {
	repo   repoInfo
	app    *ghapp.App
	source string
	// key goes in the repository's secret; nil for sources repo and org.
	key *ghapp.Key
	// pollKey signs the poll for the installation, when one is at hand.
	pollKey      *ghapp.Key
	repoVars     map[string]string
	repoSecret   bool
	installed    *ghapp.Installation
	maybeInstall bool
	// deleteKey says key is a file only the secret is to hold.
	deleteKey bool
	orgSec    *orgSecretInfo
}

func (s *appSession) installRepo(full string, in installOpts) error {
	r, err := s.repo(full)
	if err != nil {
		return err
	}

	rec := in.rec
	if rec == nil {
		rec, err = s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()
	}

	p, err := s.planRepoInstall(r, rec, in)
	if err != nil {
		return err
	}

	if p.installed != nil && p.installed.RepositorySelection == visibilityAll {
		s.warnf("the installation is on all of %s's repositories, rather than selected ones; change it on %s", r.ownerName(), s.installationURL(p.app, p.installed.ID))
	}

	if p.source == sourceRepo && !p.maybeInstall && p.installed != nil && len(missingIdentity(p.app, p.repoVars)) == 0 {
		s.sayf("%s is set up already: it holds the app %s's credentials, with the key %s, and the app is installed on it (installation %d).",
			full, p.app.Slug, orDash(p.repoVars[varFingerprint]), p.installed.ID)

		p.recordHolder(full)

		// The app may have been found elsewhere than the record just now.
		return s.saveRecord(rec)
	}

	if !s.apply {
		s.sayf("Would install the app %s on %s:", s.bold(p.app.Slug), s.bold(full))
	} else {
		s.planInstall(p.source == sourceNew, full)
	}

	if err := s.newKeyIfAsked(p, in); err != nil {
		return err
	}

	if p.source == sourceNew {
		s.stepDone()
	}

	spot := installSpot{owner: r.ownerName(), ownerID: r.Owner.ID, repo: full, repoID: r.ID}
	if err := s.waitForInstall(p.app, p.pollKey, spot, p.installed != nil); err != nil {
		if p.key != nil && p.deleteKey && s.apply {
			s.warnf("the key %s is still on disk", p.key.Describe())
		}

		return err
	}

	s.stepDone()

	if err := s.giveRepoCreds(p, in); err != nil {
		return err
	}

	s.stepDone()

	if p.deleteKey {
		if err := s.deleteKeyFile(p.key); err != nil {
			return err
		}
	}

	s.stepDone()

	p.recordHolder(full)

	if err := s.saveRecord(rec); err != nil {
		return err
	}

	s.stepDone()

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")

		return nil
	}

	s.sayf("Installed the app %s on %s, with the key from source %s%s.", s.bold(p.app.Slug), s.bold(full), p.source, keySuffix(p.key))

	return nil
}

// recordHolder records full as a holder of the key its secret holds: the
// key given it, or with source repo the one its variable names.
func (p *repoPlan) recordHolder(full string) {
	switch {
	case p.key != nil && p.key.Fingerprint != "":
		p.app.AddHolder(p.key.Fingerprint, full)
	case p.source == sourceRepo && p.repoVars[varFingerprint] != "":
		p.app.AddHolder(p.repoVars[varFingerprint], full)
	}
}

// planInstall names install's steps, for the report when it stops.
func (s *appSession) planInstall(newKey bool, target string) {
	steps := []string{"install the app on " + target, "give " + target + " the app's credentials", "delete the key file", "record " + target + " as a holder"}
	if newKey {
		steps = append([]string{"get a new key"}, steps...)
	}

	s.plan(steps...)
}

func keySuffix(key *ghapp.Key) string {
	if key == nil || key.Fingerprint == "" {
		return ""
	}

	return ", " + key.Fingerprint
}

// planRepoInstall finds the app and picks the key, as B13, B14 and B15
// say, changing nothing.
func (s *appSession) planRepoInstall(r repoInfo, rec *ghapp.RecordFile, in installOpts) (*repoPlan, error) {
	full, owner, isOrg := r.FullName, r.ownerName(), r.ownerIsOrg()
	p := &repoPlan{repo: r, source: in.source}

	var fileKey *ghapp.Key

	if in.keyFile != "" {
		key, err := ghapp.ReadKeyFile(in.keyFile)
		if err != nil {
			return nil, err
		}

		fileKey, p.source = key, sourceFile
	}

	if in.app != nil {
		p.app = in.app
	} else {
		found, err := s.findApp(rec, findOpts{owner: owner, isOrg: isOrg, repo: full, flags: in.ids, key: fileKey, partial: p.source == sourceNew})
		if err != nil {
			return nil, err
		}

		p.app = found.app
	}

	vars, err := s.variables(full)
	if err != nil {
		return nil, err
	}

	p.repoVars = appOnly(vars)

	if p.repoSecret, err = s.hasSecret(full); err != nil {
		return nil, err
	}

	freePrivate := false
	if isOrg && r.Visibility != visibilityPublic && (p.source == sourceAuto || p.source == sourceOrg || p.source == sourceRecord) {
		if freePrivate, err = s.orgFree(owner); err != nil {
			return nil, err
		}
	}

	if err := s.pickRepoKey(p, in, fileKey, freePrivate); err != nil {
		return nil, err
	}

	if p.key != nil && p.key.Fingerprint != "" && (p.source == sourceFile) {
		if err := s.verifyKey(p.app, p.key); err != nil {
			return nil, err
		}

		p.deleteKey = p.app.KeyStore != ghapp.StoreFile || !sameFile(p.key.Path, p.app.KeyFile)
	}

	switch {
	case p.key != nil && p.key.Fingerprint != "":
		p.pollKey = p.key
	case in.key != nil:
		p.pollKey = in.key
	case p.app.KeyStore == ghapp.StoreFile || p.app.KeyStore == ghapp.StoreKeyring:
		p.pollKey = s.keyAtHand(p.app)
	}

	return p, s.checkInstalled(p, owner, full, isOrg)
}

// pickRepoKey picks the key source, as B14 and B15 say.
func (s *appSession) pickRepoKey(p *repoPlan, in installOpts, fileKey *ghapp.Key, freePrivate bool) error {
	full, owner, isOrg := p.repo.FullName, p.repo.ownerName(), p.repo.ownerIsOrg()
	repoFP := p.repoVars[varFingerprint]

	orgHas := func() (bool, error) {
		if !isOrg || freePrivate {
			return false, nil
		}

		if err := s.requireAdminOrg("checking " + owner + "'s secret"); err != nil {
			return false, err
		}

		sec, err := s.orgSecret(owner)
		p.orgSec = sec

		return sec != nil, err
	}

	switch p.source {
	case sourceFile:
		p.key = fileKey
	case sourceMemory:
		p.key = in.key
	case sourceNew:
		p.key = &ghapp.Key{}
		p.deleteKey = true
	case sourceRepo:
		if !p.repoSecret {
			return fmt.Errorf("--key-source repo: %s has no %s of its own to keep", full, secretKey)
		}
	case sourceOrg:
		if !isOrg {
			return fmt.Errorf("--key-source org is for an organization's repository, and %s is a personal account", owner)
		}

		if freePrivate {
			return fmt.Errorf("--key-source org: %s is on GitHub Free, where the organization's secret doesn't reach %s, which is %s; use --key-source record or new",
				owner, full, p.repo.Visibility)
		}

		has, err := orgHas()
		if err != nil {
			return err
		}

		if !has {
			return fmt.Errorf("--key-source org: %s has no %s", owner, secretKey)
		}
	case sourceRecord:
		if err := s.recordSource(p, orgHas); err != nil {
			return err
		}
	case sourceAuto:
		if p.repoSecret && repoFP != "" {
			p.source = sourceRepo

			break
		}

		switch has, err := orgHas(); {
		case err != nil:
			return err
		case has:
			p.source = sourceOrg
		case p.app.KeyStore == ghapp.StoreFile || p.app.KeyStore == ghapp.StoreKeyring:
			p.source = sourceRecord
			if err := s.recordSource(p, orgHas); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no key source has a key for %s: give --key-source new, to generate one for it, or --key-file", full)
		}
	}

	if p.repoSecret && !in.force {
		switch {
		case p.source == sourceOrg:
			return fmt.Errorf("%s has its own %s, with the key %s, which would shadow the organization's; give --force to delete it",
				full, secretKey, orDash(repoFP))
		case p.key != nil && (p.key.Fingerprint == "" || p.key.Fingerprint != repoFP):
			return fmt.Errorf("%s has its own %s, with the key %s, which this would write over; give --force to",
				full, secretKey, orDash(repoFP))
		}
	}

	return nil
}

// recordSource takes the key from the App record's key store.
func (s *appSession) recordSource(p *repoPlan, orgHas func() (bool, error)) error {
	switch p.app.KeyStore {
	case ghapp.StoreOrg:
		has, err := orgHas()
		if err != nil {
			return err
		}

		if !has {
			return fmt.Errorf("the App record has key store org, but %s has no %s", p.repo.ownerName(), secretKey)
		}

		p.source = sourceOrg
	case ghapp.StoreFile, ghapp.StoreKeyring:
		key, err := s.storedKey(p.app)
		if err != nil {
			return err
		}

		p.key = key
	default:
		return fmt.Errorf("the App record keeps no key for %s (key store none): give --key-source new, or --key-file", p.app.Slug)
	}

	return nil
}

// verifyKey checks key is the app's, by signing GET /app with it, and fills
// in what the app lacks.
func (s *appSession) verifyKey(app *ghapp.App, key *ghapp.Key) error {
	info, err := s.appClient(issuer(app), key).GetApp(s.ctx)
	if err != nil {
		return fmt.Errorf("the key %s isn't the app %s's: %w", key.Fingerprint, orDash(app.Slug), err)
	}

	if app.ID != 0 && info.ID != app.ID {
		return fmt.Errorf("the key %s is the app %s's (id %d), not %s's (id %d)", key.Fingerprint, info.Slug, info.ID, app.Slug, app.ID)
	}

	if app.Owner != "" && !strings.EqualFold(info.Owner.Login, app.Owner) {
		return fmt.Errorf("the key %s is the app %s's, which belongs to %s, not %s", key.Fingerprint, info.Slug, info.Owner.Login, app.Owner)
	}

	app.ID, app.Slug, app.ClientID = info.ID, info.Slug, info.ClientID

	return nil
}

// checkInstalled finds whether the app is installed on the repository: as
// the app with a key at hand, or from the organization's installations.
func (s *appSession) checkInstalled(p *repoPlan, owner, full string, isOrg bool) error {
	_, name := splitRepo(full)

	if p.pollKey != nil && p.pollKey.Fingerprint != "" && p.app.ClientID != "" {
		inst, _, err := s.appClient(issuer(p.app), p.pollKey).Installation(s.ctx, owner, name)
		if err != nil {
			if isRateLimit(err) {
				return err
			}

			// A key the secret is to hold must be one GitHub accepts; only
			// a key held just to check the installation, or a call that
			// didn't reach GitHub, can give way to the browser.
			if se, ok := errors.AsType[*ghapp.StatusError](err); ok && se.Status == http.StatusUnauthorized && p.pollKey == p.key {
				return fmt.Errorf("the key %s, which would go in %s's secret, doesn't work as the app %s: %w", p.key.Fingerprint, full, p.app.Slug, err)
			}

			s.warnf("can't check the installation as the app: %v", err)
			p.pollKey = nil
		} else {
			p.installed = inst
		}

		return nil
	}

	if isOrg {
		inst, err := s.orgAppInstallationIfKnown(owner, p.app)
		if err != nil {
			return err
		}

		if inst != nil && inst.RepositorySelection == visibilityAll {
			p.installed = &ghapp.Installation{ID: inst.ID, RepositorySelection: inst.RepositorySelection}
		}
	}

	p.maybeInstall = p.installed == nil

	return nil
}

// orgAppInstallation is the app's installation in org, from gh's token: nil
// when it isn't installed, and an error when the installations can't be
// listed.
func (s *appSession) orgAppInstallation(org string, app *ghapp.App) (*orgInstallation, error) {
	insts, err := s.orgInstallations(org)
	if err != nil {
		return nil, fmt.Errorf("listing %s's installations: %w", org, err)
	}

	for _, in := range insts {
		if (app.ID != 0 && in.AppID == app.ID) || (app.Slug != "" && in.AppSlug == app.Slug) {
			return &in, nil
		}
	}

	return nil, nil
}

// orgAppInstallationIfKnown is orgAppInstallation where a listing that
// fails, short of a rate limit, only means it isn't known to be installed.
func (s *appSession) orgAppInstallationIfKnown(org string, app *ghapp.App) (*orgInstallation, error) {
	inst, err := s.orgAppInstallation(org, app)
	if err != nil && !isRateLimit(err) {
		s.trace("can't list " + org + "'s installations: " + err.Error())

		return nil, nil
	}

	return inst, err
}

// newKeyIfAsked gets the key for --key-source new from the browser, as B16
// says.
func (s *appSession) newKeyIfAsked(p *repoPlan, _ installOpts) error {
	if p.source != sourceNew {
		return nil
	}

	key, err := s.generateKey(p.app)
	if err != nil {
		return err
	}

	if !s.apply {
		return nil
	}

	if err := s.verifyKey(p.app, key); err != nil {
		return err
	}

	p.key, p.pollKey = key, key

	if p.installed == nil {
		_, name := splitRepo(p.repo.FullName)

		inst, _, err := s.appClient(issuer(p.app), key).Installation(s.ctx, p.repo.ownerName(), name)
		if isRateLimit(err) {
			return err
		}

		if err == nil {
			p.installed = inst
		}
	}

	return nil
}

// generateKey sends the operator to the app's private keys to generate a
// key, and waits for its download, as B16 says. Without --apply it says it
// would.
func (s *appSession) generateKey(app *ghapp.App) (*ghapp.Key, error) {
	page := s.appSettingsURL(app, "key_pairs")
	if app.Slug == "" {
		page = s.server + "/settings/apps"
		if app.OwnerType == ghapp.OwnerOrganization {
			page = s.server + "/organizations/" + url.PathEscape(app.Owner) + "/settings/apps"
		}
	}

	dir := ghapp.DownloadDir(s.env.Lookup)
	if !s.apply {
		s.openPage("the app's private keys", "generate a private key", page)
		s.sayf("  would wait for the key's download in %s, and move it to %s", dir, s.keysDir())

		return &ghapp.Key{}, nil
	}

	action := "click \"Generate a private key\" there"
	if app.Slug == "" {
		action = "pick the app " + orDash(app.ClientID) + " there, and generate a private key on its page"
	}

	waiting, err := ghapp.KeyWait{Dir: dir, Prefix: app.Slug, Typed: s.stdinTerminal(), Into: s.keysDir()}.Begin()
	if err != nil {
		return nil, err
	}

	s.openPage("the app's private keys", action, page)
	s.sayf("Waiting for the key's download in %s, up to an hour%s.", dir, typedHint(s.stdinTerminal() != nil))

	ctx, cancel := context.WithTimeout(s.ctx, browserWait)
	defer cancel()

	key, err := waiting.Wait(ctx)
	if err != nil {
		return nil, err
	}

	s.sayf("Got the key %s, moved to %s.", s.bold(key.Fingerprint), key.Path)

	return key, nil
}

func typedHint(terminal bool) string {
	if terminal {
		return ", or type its path and Enter"
	}

	return ""
}

// installSpot is where an app is to be installed: one repository, or with
// repo empty the owner as a whole. The ids, when known, pick it on the
// install page.
type installSpot struct {
	owner   string
	ownerID int64
	repo    string
	repoID  int64
}

// waitForInstall opens the install page and waits until the app is
// installed on the repository, or with repo empty on the organization owner,
// as B3 says. installed skips it.
func (s *appSession) waitForInstall(app *ghapp.App, key *ghapp.Key, at installSpot, installed bool) error {
	owner, repo := at.owner, at.repo
	page := s.installURL(app, at.ownerID, at.repoID)

	if installed {
		on := repo
		if on == "" {
			on = owner
		}

		s.sayf("The app %s is installed on %s already.", app.Slug, on)

		return nil
	}

	choice := "\"All repositories\""
	on := owner + " as a whole"

	if repo != "" {
		choice = "\"Only select repositories\" and " + repo
		on = repo
	}

	what := on + ", picking " + choice
	if at.ownerID != 0 {
		what = on + ", with " + choice + " picked"
	}

	if !s.apply {
		s.openPage("the app's install page", "install it on "+what, page)

		if key == nil {
			s.sayf("  would wait for Enter once it is installed")
		} else {
			s.sayf("  would wait until it is installed, checking as the app")
		}

		return nil
	}

	if key == nil && s.stdinTerminal() == nil {
		return fmt.Errorf("install the app on %s at %s, then run this again, or run it from a terminal, where it can wait for Enter: "+
			"with no key at hand, it can't check the installation itself", what, page)
	}

	s.openPage("the app's install page", "install the app "+s.bold(app.Slug)+" there, on "+what, page)

	if key == nil {
		return s.waitEnter("Waiting for the installation.")
	}

	inst, err := s.pollInstallation(app, key, owner, repo)
	if err != nil {
		return err
	}

	s.sayf("The app is installed: installation %d, %s repositories.", inst.ID, inst.RepositorySelection)

	switch {
	case repo != "" && inst.RepositorySelection == visibilityAll:
		s.warnf("the installation is on all of %s's repositories, rather than selected ones; change it on %s", owner, s.installationURL(app, inst.ID))
	case repo == "" && inst.RepositorySelection != visibilityAll:
		s.warnf("the installation is on selected repositories only, so only those can get tokens; change it on %s", s.installationURL(app, inst.ID))
	}

	return nil
}

// pollInstallation polls as the app until it is installed, no more often
// than every five seconds or the x-poll-interval GitHub gives, up to an
// hour.
func (s *appSession) pollInstallation(app *ghapp.App, key *ghapp.Key, owner, repo string) (*ghapp.Installation, error) {
	ctx, cancel := context.WithTimeout(s.ctx, browserWait)
	defer cancel()

	_, name := "", ""
	if repo != "" {
		_, name = splitRepo(repo)
	}

	client := s.appClient(issuer(app), key)

	for {
		inst, resp, err := client.Installation(ctx, owner, name)
		if err != nil {
			return nil, fmt.Errorf("waiting for the installation: %w", err)
		}

		if inst != nil {
			return inst, nil
		}

		wait := pollInterval
		if secs, err := strconv.Atoi(resp.Header.Get("X-Poll-Interval")); err == nil && time.Duration(secs)*time.Second > wait {
			wait = time.Duration(secs) * time.Second
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the installation: %w; nothing was set", ctx.Err())
		case <-time.After(wait):
		}
	}
}

// giveRepoCreds sets the repository's variables and secret, or makes the
// organization's visible to it.
func (s *appSession) giveRepoCreds(p *repoPlan, in installOpts) error {
	full := p.repo.FullName
	owner := p.repo.ownerName()

	switch p.source {
	case sourceRepo:
		for _, kv := range missingIdentity(p.app, p.repoVars) {
			if err := s.ghChange(gh("variable", "set", kv[0], "--repo", full, "--body", kv[1])); err != nil {
				return err
			}
		}

		s.sayf("Keeping %s's own secret, with the key %s.", full, orDash(p.repoVars[varFingerprint]))

		return nil
	case sourceOrg:
		// The repository's own credentials go only once the organization's
		// reach it, so a refusal keeps the key it has.
		if err := s.selectRepoInOrg(owner, p); err != nil {
			return err
		}

		// Its own variables win over the organization's, so they go too,
		// and without a secret of its own they name no key it holds.
		if (p.repoSecret && in.force) || (!p.repoSecret && len(p.repoVars) > 0) {
			return s.deleteRepoCreds(full, p.repoVars, p.repoSecret)
		}

		return nil
	}

	return s.setRepoCreds(full, p.app, p.key)
}

// selectRepoInOrg makes the organization's secret and variables visible to
// the repository, leaving alone those visible to all or private
// repositories already.
func (s *appSession) selectRepoInOrg(org string, p *repoPlan) error {
	vis, err := s.orgVarVisibility(org)
	if err != nil {
		return err
	}

	sees := func(v string) bool {
		return v == visibilityAll || (v == visibilityPrivate && p.repo.Visibility != visibilityPublic)
	}

	secret := p.orgSec != nil && !sees(p.orgSec.Visibility)
	if p.orgSec != nil && p.orgSec.Visibility == visibilityPrivate && p.repo.Visibility == visibilityPublic {
		return fmt.Errorf("%s's secret is visible to private repositories, which leaves out %s, a public one; "+
			"make it visible to all or selected repositories, or use --key-source record or new", org, p.repo.FullName)
	}

	vars := map[string]string{}

	for name, v := range vis {
		if sees(v) {
			continue
		}

		// Only a selected variable takes a list of repositories.
		if v != visibilitySelected {
			return fmt.Errorf("%s's variable %s is visible to %s repositories, which leaves out %s; make it visible to all or selected repositories",
				org, name, v, p.repo.FullName)
		}

		vars[name] = v
	}

	// Workflows need every variable that names the app.
	for _, kv := range missingIdentity(p.app, vis) {
		if err := s.setOrgVariable(org, kv[0], kv[1], visibilitySelected, false); err != nil {
			return err
		}

		vars[kv[0]] = visibilitySelected
	}

	if !secret && len(vars) == 0 {
		s.sayf("%s's secret and variables are visible to %s already.", org, p.repo.FullName)

		return nil
	}

	return s.orgSelection(org, "PUT", p.repo.ID, vars, secret)
}

// installOrg installs the app on the organization as a whole, as B20 says.
func (s *appSession) installOrg(org string, in installOpts) error {
	orgID, err := s.requireOrg(org)
	if err != nil {
		return err
	}

	if err := s.requireAdminOrg("--org"); err != nil {
		return err
	}

	if in.source == sourceRepo {
		return errors.New("--key-source repo is for one repository; with --org there is no repository's secret to keep")
	}

	rec, err := s.openRecord()
	if err != nil {
		return err
	}
	defer rec.Close()

	var key *ghapp.Key

	if in.keyFile != "" {
		if key, err = ghapp.ReadKeyFile(in.keyFile); err != nil {
			return err
		}

		in.source = sourceFile
	}

	found, err := s.findApp(rec, findOpts{owner: org, isOrg: true, flags: in.ids, key: key, partial: in.source == sourceNew})
	if err != nil {
		return err
	}

	app := found.app

	orgVars, err := s.variables(org)
	if err != nil {
		return orgCallError(err, "reading "+org+"'s variables")
	}

	sec, err := s.orgSecret(org)
	if err != nil {
		return err
	}

	orgFP := orgVars[varFingerprint]

	switch in.source {
	case sourceAuto:
		switch {
		case sec != nil:
			in.source = sourceOrg
		case app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring:
			in.source = sourceRecord
		default:
			return fmt.Errorf("no key source has a key for %s: give --key-source new, or --key-file", org)
		}
	case sourceOrg:
		if sec == nil {
			return fmt.Errorf("--key-source org: %s has no %s", org, secretKey)
		}
	}

	deleteKey := false

	switch in.source {
	case sourceRecord:
		if app.KeyStore == ghapp.StoreOrg && sec != nil {
			in.source = sourceOrg

			break
		}

		if app.KeyStore != ghapp.StoreFile && app.KeyStore != ghapp.StoreKeyring {
			return fmt.Errorf("the App record keeps no key for %s (key store %s): give --key-source new, or --key-file", app.Slug, app.KeyStore)
		}

		if key, err = s.storedKey(app); err != nil {
			return err
		}
	case sourceFile:
		if err := s.verifyKey(app, key); err != nil {
			return err
		}

		deleteKey = app.KeyStore != ghapp.StoreFile || !sameFile(key.Path, app.KeyFile)
	case sourceNew:
		key, deleteKey = &ghapp.Key{}, true
	}

	if sec != nil && in.source != sourceOrg && !in.force && (key.Fingerprint == "" || key.Fingerprint != orgFP) {
		return fmt.Errorf("%s has the app's secret already, with the key %s, which this would write over; give --force to", org, orDash(orgFP))
	}

	// Only a selected secret takes a list of repositories, and one with
	// another visibility can't be widened without its value.
	if in.source == sourceOrg && sec != nil && sec.Visibility != visibilityAll && sec.Visibility != visibilitySelected {
		return fmt.Errorf("%s's secret is visible to %s repositories, and can't be made visible to all of them without its key: give --key-file or --key-source new",
			org, sec.Visibility)
	}

	free, err := s.orgFree(org)
	if err != nil {
		return err
	}

	if free {
		if err := s.warnFreeOrg(org); err != nil {
			return err
		}
	}

	pollKey := key
	if pollKey == nil && (app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring) {
		pollKey = s.keyAtHand(app)
	}

	var (
		installed bool
		instID    int64
		selection string
	)

	if pollKey != nil && pollKey.Fingerprint != "" {
		inst, _, err := s.appClient(issuer(app), pollKey).Installation(s.ctx, org, "")
		if isRateLimit(err) {
			return err
		}

		if err == nil && inst != nil {
			installed, instID, selection = true, inst.ID, inst.RepositorySelection
		}
	} else {
		inst, err := s.orgAppInstallationIfKnown(org, app)
		if err != nil {
			return err
		}

		if inst != nil {
			installed, instID, selection = true, inst.ID, inst.RepositorySelection
		}
	}

	if installed && selection != visibilityAll {
		s.warnf("the installation is on selected repositories only, so only those can get tokens; change it to all repositories on %s", s.installationURL(app, instID))
	}

	if !s.apply {
		s.sayf("Would install the app %s on %s as a whole:", s.bold(app.Slug), s.bold(org))
	} else {
		s.planInstall(in.source == sourceNew, org)
	}

	if in.source == sourceNew {
		if key, err = s.generateKey(app); err != nil {
			return err
		}

		if s.apply {
			if err := s.verifyKey(app, key); err != nil {
				return err
			}

			pollKey = key
		}

		s.stepDone()
	}

	if err := s.waitForInstall(app, pollKey, installSpot{owner: org, ownerID: orgID}, installed); err != nil {
		return err
	}

	s.stepDone()

	if in.source == sourceOrg {
		err = s.widenOrgCreds(org, app, orgVars)
	} else {
		err = s.setOrgCreds(org, app, key, visibilityAll, orgVars)
	}

	if err != nil {
		return err
	}

	s.stepDone()

	if deleteKey {
		if err := s.deleteKeyFile(key); err != nil {
			return err
		}
	}

	s.stepDone()

	if key != nil && key.Fingerprint != "" {
		app.AddHolder(key.Fingerprint, org)
	}

	if err := s.saveRecord(rec); err != nil {
		return err
	}

	s.stepDone()

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")

		return nil
	}

	s.sayf("Installed the app %s on %s as a whole. Repositories with their own %s keep it, since it wins over the organization's.",
		s.bold(app.Slug), s.bold(org), secretKey)

	return nil
}

// widenOrgCreds makes the organization's variables visible to all its
// repositories, and its secret, whose value isn't at hand, to each of its
// repositories now.
func (s *appSession) widenOrgCreds(org string, app *ghapp.App, orgVars map[string]string) error {
	for _, name := range appVars {
		if v, ok := orgVars[name]; ok {
			if err := s.setOrgVariable(org, name, v, visibilityAll, true); err != nil {
				return err
			}
		}
	}

	// Workflows need every variable that names the app.
	for _, kv := range missingIdentity(app, orgVars) {
		if err := s.setOrgVariable(org, kv[0], kv[1], visibilityAll, false); err != nil {
			return err
		}
	}

	sec, err := s.orgSecret(org)
	if err != nil || sec == nil || sec.Visibility == visibilityAll {
		return err
	}

	repos, err := s.ownerRepos(org, true)
	if err != nil {
		return err
	}

	// A repository the secret is visible to already keeps it, even when the
	// listing leaves it out.
	ids, err := s.orgSelectedRepos(org, "secrets", secretKey)
	if err != nil {
		return err
	}

	for _, r := range repos {
		if !slices.Contains(ids, r.ID) {
			ids = append(ids, r.ID)
		}
	}

	if err := s.orgSetSelection(org, ids); err != nil {
		return err
	}

	s.warnf("%s's secret is now visible to each of its %d repositories, but not to ones made later, since it can't be made visible to all without its value; "+
		"run this again, or `install --repo`, for those", org, len(ids))

	return nil
}

// warnFreeOrg warns that a Free organization's credentials don't reach its
// private and internal repositories, naming them.
func (s *appSession) warnFreeOrg(org string) error {
	repos, err := s.ownerRepos(org, true)
	if isRateLimit(err) {
		return err
	}

	if err != nil {
		s.warnf("%s is on GitHub Free, where its secrets and variables reach its public repositories only", org)

		return nil //nolint:nilerr // Only a warning, without the list.
	}

	var private []string

	for _, r := range repos {
		if r.Visibility != visibilityPublic {
			private = append(private, r.FullName)
		}
	}

	slices.Sort(private)

	if len(private) == 0 {
		return nil
	}

	s.warnf("%s is on GitHub Free, where its secrets and variables reach its public repositories only; these won't get them: %s",
		org, strings.Join(private, ", "))

	return nil
}
